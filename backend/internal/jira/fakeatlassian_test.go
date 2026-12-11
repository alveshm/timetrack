package jira_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeAtlassian imita o que o sistema usa da Atlassian: o token endpoint (com
// refresh token rotativo), accessible-resources, /me e /rest/api/3/myself.
type fakeAtlassian struct {
	t   *testing.T
	srv *httptest.Server

	mu sync.Mutex
	// codes: código de autorização -> conta.
	codes map[string]string
	// access e refresh: token -> conta. Um refresh usado deixa de valer.
	access  map[string]string
	refresh map[string]string
	seq     int

	sites     []map[string]any
	refreshes int
	// throttle faz as próximas N chamadas a /myself responderem 429.
	throttle     int
	myselfCalls  int
	noRefreshTok bool

	// Issues do site falso (fakejira_test.go).
	issues  []*fakeIssue
	viewed  map[string][]string // conta -> chaves abertas, da mais recente
	jqls    []string
	jiraErr int            // as próximas N chamadas de issues respondem 500
	gets    map[string]int // GET /issue/{key} por chave

	// Worklogs do site falso (fakeworklogs_test.go).
	worklogs []*fakeWorklog
	wlSeq    int
	wlCalls  []string
	// wlErr faz as próximas N chamadas de worklog responderem 500.
	wlErr int
	// loseCreate faz as próximas N criações gravarem o worklog e responderem
	// 500, como se a resposta se perdesse no caminho.
	loseCreate int
	// noWorklogFor são as contas que o Jira proíbe de registrar horas.
	noWorklogFor []string
	// onWorklog roda (sem a trava) antes de cada chamada de worklog.
	onWorklog func(method string)
	// Projetos onde se cria issues (fakecreate_test.go).
	projects map[string]*fakeProject
	created  []map[string]any // corpos de POST /issue, em ordem
}

func newFakeAtlassian(t *testing.T) *fakeAtlassian {
	f := &fakeAtlassian{
		t:       t,
		codes:   map[string]string{},
		access:  map[string]string{},
		refresh: map[string]string{},
		gets:    map[string]int{},
		sites: []map[string]any{{
			"id": "cloud-1", "url": "https://empresa.atlassian.net", "name": "empresa",
			"scopes": []string{"read:jira-work", "write:jira-work", "read:jira-user"},
		}},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth/token", f.token)
	mux.HandleFunc("GET /oauth/token/accessible-resources", f.withToken(func(w http.ResponseWriter, _ *http.Request, _ string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		writeJSON(w, http.StatusOK, f.sites)
	}))
	mux.HandleFunc("GET /me", f.withToken(func(w http.ResponseWriter, _ *http.Request, account string) {
		writeJSON(w, http.StatusOK, map[string]string{"account_id": account, "name": "Nome " + account, "email": account + "@empresa.com"})
	}))
	mux.HandleFunc("GET /ex/jira/{cloud}/rest/api/3/myself", f.withToken(func(w http.ResponseWriter, r *http.Request, account string) {
		f.mu.Lock()
		f.myselfCalls++
		throttled := f.throttle > 0
		if throttled {
			f.throttle--
		}
		f.mu.Unlock()
		if r.PathValue("cloud") != "cloud-1" {
			writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"site desconhecido"}})
			return
		}
		if throttled {
			w.Header().Set("Retry-After", "0")
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"errorMessages": []string{"devagar"}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"accountId": account, "displayName": "Nome " + account, "active": true})
	}))
	f.issueRoutes(mux)
	f.worklogRoutes(mux)
	f.createRoutes(mux)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// issueCode prepara um código de autorização para a conta.
func (f *fakeAtlassian) issueCode(code, account string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.codes[code] = account
}

// revokeAll invalida todos os tokens (a pessoa tirou o acesso do app).
func (f *fakeAtlassian) revokeAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.access = map[string]string{}
	f.refresh = map[string]string{}
}

func (f *fakeAtlassian) refreshCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refreshes
}

func (f *fakeAtlassian) withToken(h func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		f.mu.Lock()
		account, ok := f.access[tok]
		f.mu.Unlock()
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"code": 401, "message": "Unauthorized"})
			return
		}
		h(w, r, account)
	}
}

func (f *fakeAtlassian) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	if r.PostForm.Get("client_id") != "jira-app" || r.PostForm.Get("client_secret") != "jira-secret" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "access_denied"})
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var account string
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		a, ok := f.codes[r.PostForm.Get("code")]
		if !ok || r.PostForm.Get("redirect_uri") != "http://horas.test/api/v1/integrations/jira/callback" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid_grant"})
			return
		}
		delete(f.codes, r.PostForm.Get("code"))
		account = a
	case "refresh_token":
		rt := r.PostForm.Get("refresh_token")
		a, ok := f.refresh[rt]
		if !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid_grant", "error_description": "Unknown or invalid refresh token."})
			return
		}
		delete(f.refresh, rt) // rotativo: o antigo deixa de valer
		f.refreshes++
		account = a
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
		return
	}
	f.seq++
	at, rt := fmt.Sprintf("at-%d", f.seq), fmt.Sprintf("rt-%d", f.seq)
	f.access[at] = account
	body := map[string]any{
		"access_token": at, "token_type": "Bearer", "expires_in": 3600,
		"scope": "read:jira-work write:jira-work read:jira-user offline_access",
	}
	if !f.noRefreshTok {
		f.refresh[rt] = account
		body["refresh_token"] = rt
	}
	writeJSON(w, http.StatusOK, body)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
