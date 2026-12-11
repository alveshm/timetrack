package outlook_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeMicrosoft imita o que o sistema usa da Microsoft: o token endpoint do
// identity platform (com refresh token rotativo), /me, o delta de
// /me/calendarView e as assinaturas de webhook do Graph.
type fakeMicrosoft struct {
	t   *testing.T
	srv *httptest.Server

	mu sync.Mutex
	// codes: código de autorização -> conta. access e refresh: token -> conta.
	codes   map[string]string
	access  map[string]string
	refresh map[string]string
	seq     int
	// revoked faz a próxima renovação responder invalid_grant.
	revoked   bool
	refreshes int

	accounts  map[string]fakeAccount
	calendars map[string]*fakeCalendar
	// pageSize é o tamanho das páginas do delta (pequeno para testar paginação).
	pageSize int
	// throttle faz as próximas N chamadas ao delta responderem 429.
	throttle int
	prefer   []string

	subs     map[string]*fakeSub
	subCalls []string
}

type fakeAccount struct{ ID, Name, Mail string }

type fakeCalendar struct {
	events map[string]map[string]any
	// changes é o histórico de ids mudados; um deltatoken é uma posição nele.
	changes []string
	// minToken: tokens abaixo disso o Graph "esqueceu" (respondem 410).
	minToken int
}

type fakeSub struct {
	ID, Account, ClientState, NotificationURL, Resource, ChangeType string
	Expires                                                         time.Time
}

func newFakeMicrosoft(t *testing.T) *fakeMicrosoft {
	f := &fakeMicrosoft{
		t:         t,
		codes:     map[string]string{},
		access:    map[string]string{},
		refresh:   map[string]string{},
		accounts:  map[string]fakeAccount{},
		calendars: map[string]*fakeCalendar{},
		subs:      map[string]*fakeSub{},
		pageSize:  2,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /tenant-1/oauth2/v2.0/token", f.token)
	mux.HandleFunc("GET /v1.0/me", f.withToken(f.me))
	mux.HandleFunc("GET /v1.0/me/calendarView/delta", f.withToken(f.delta))
	mux.HandleFunc("POST /v1.0/subscriptions", f.withToken(f.createSub))
	mux.HandleFunc("PATCH /v1.0/subscriptions/{id}", f.withToken(f.renewSub))
	mux.HandleFunc("DELETE /v1.0/subscriptions/{id}", f.withToken(f.deleteSub))
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMicrosoft) graphURL() string { return f.srv.URL + "/v1.0" }

// addAccount cadastra uma conta e devolve um código de autorização dela.
func (f *fakeMicrosoft) addAccount(id, name, mail string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accounts[id] = fakeAccount{ID: id, Name: name, Mail: mail}
	if f.calendars[id] == nil {
		f.calendars[id] = &fakeCalendar{events: map[string]map[string]any{}}
	}
	f.seq++
	code := fmt.Sprintf("code-%d", f.seq)
	f.codes[code] = id
	return code
}

// put cria ou muda um evento na agenda da conta.
func (f *fakeMicrosoft) put(account string, ev map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calendars[account]
	id := ev["id"].(string)
	c.events[id] = ev
	c.changes = append(c.changes, id)
}

// remove apaga um evento.
func (f *fakeMicrosoft) remove(account, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calendars[account]
	delete(c.events, id)
	c.changes = append(c.changes, id)
}

// forgetDeltas faz os deltatokens atuais da conta pararem de valer.
func (f *fakeMicrosoft) forgetDeltas(account string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calendars[account]
	c.minToken = len(c.changes) + 1
}

// expireAccess faz todos os access tokens pararem de valer (força o refresh).
func (f *fakeMicrosoft) expireAccess() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.access = map[string]string{}
}

func (f *fakeMicrosoft) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if r.PostForm.Get("client_id") != "outlook-app" || r.PostForm.Get("client_secret") != "outlook-secret" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var account string
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		var ok bool
		if account, ok = f.codes[r.PostForm.Get("code")]; !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		delete(f.codes, r.PostForm.Get("code"))
		if r.PostForm.Get("redirect_uri") != "http://horas.test/api/v1/integrations/outlook/callback" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "error_description": "redirect_uri"})
			return
		}
	case "refresh_token":
		f.refreshes++
		var ok bool
		account, ok = f.refresh[r.PostForm.Get("refresh_token")]
		if !ok || f.revoked {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "invalid_grant", "error_description": "AADSTS700082: The refresh token has expired.\r\nTrace ID: x",
			})
			return
		}
		delete(f.refresh, r.PostForm.Get("refresh_token"))
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
		return
	}
	f.seq++
	at, rt := fmt.Sprintf("at-%d", f.seq), fmt.Sprintf("rt-%d", f.seq)
	f.access[at], f.refresh[rt] = account, account
	writeJSON(w, http.StatusOK, map[string]any{
		"token_type": "Bearer", "access_token": at, "refresh_token": rt, "expires_in": 3600,
		"scope": "Calendars.Read User.Read offline_access",
	})
}

func (f *fakeMicrosoft) withToken(h func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		account, ok := f.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		f.mu.Unlock()
		if !ok {
			writeJSON(w, http.StatusUnauthorized, graphErr("InvalidAuthenticationToken", "Access token has expired"))
			return
		}
		h(w, r, account)
	}
}

func (f *fakeMicrosoft) me(w http.ResponseWriter, _ *http.Request, account string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.accounts[account]
	writeJSON(w, http.StatusOK, map[string]any{"id": a.ID, "displayName": a.Name, "mail": a.Mail, "userPrincipalName": a.Mail})
}

func (f *fakeMicrosoft) delta(w http.ResponseWriter, r *http.Request, account string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prefer = append(f.prefer, r.Header.Get("Prefer"))
	if f.throttle > 0 {
		f.throttle--
		w.Header().Set("Retry-After", "0")
		writeJSON(w, http.StatusTooManyRequests, graphErr("TooManyRequests", "slow down"))
		return
	}
	c := f.calendars[account]
	q := r.URL.Query()
	link := func(k, v string) string {
		return f.graphURL() + "/me/calendarView/delta?" + url.Values{k: {v}}.Encode()
	}

	if tok := q.Get("$deltatoken"); tok != "" {
		n, _ := strconv.Atoi(tok)
		if n < c.minToken {
			writeJSON(w, http.StatusGone, graphErr("SyncStateNotFound", "The sync state generation is not found."))
			return
		}
		var out []any
		seen := map[string]bool{}
		for _, id := range c.changes[min(n, len(c.changes)):] {
			if seen[id] {
				continue
			}
			seen[id] = true
			if ev, ok := c.events[id]; ok {
				out = append(out, ev)
			} else {
				out = append(out, map[string]any{"id": id, "@removed": map[string]string{"reason": "deleted"}})
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"value": nonNil(out), "@odata.deltaLink": link("$deltatoken", strconv.Itoa(len(c.changes)))})
		return
	}

	// Leitura completa: os eventos atuais, em páginas.
	if q.Get("$skiptoken") == "" && (q.Get("startDateTime") == "" || q.Get("endDateTime") == "") {
		writeJSON(w, http.StatusBadRequest, graphErr("ErrorInvalidParameter", "startDateTime e endDateTime"))
		return
	}
	ids := make([]string, 0, len(c.events))
	for id := range c.events {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	offset, _ := strconv.Atoi(q.Get("$skiptoken"))
	end := min(offset+f.pageSize, len(ids))
	page := []any{}
	for _, id := range ids[offset:end] {
		page = append(page, c.events[id])
	}
	body := map[string]any{"value": page}
	if end < len(ids) {
		body["@odata.nextLink"] = link("$skiptoken", strconv.Itoa(end))
	} else {
		body["@odata.deltaLink"] = link("$deltatoken", strconv.Itoa(len(c.changes)))
	}
	writeJSON(w, http.StatusOK, body)
}

func (f *fakeMicrosoft) createSub(w http.ResponseWriter, r *http.Request, account string) {
	var in struct {
		ChangeType, NotificationURL, Resource, ClientState string
		ExpirationDateTime                                 time.Time
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, graphErr("BadRequest", err.Error()))
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	s := &fakeSub{
		ID: fmt.Sprintf("sub-%d", f.seq), Account: account, ClientState: in.ClientState,
		NotificationURL: in.NotificationURL, Resource: in.Resource, ChangeType: in.ChangeType, Expires: in.ExpirationDateTime,
	}
	f.subs[s.ID] = s
	f.subCalls = append(f.subCalls, "POST")
	writeJSON(w, http.StatusCreated, map[string]any{"id": s.ID, "expirationDateTime": s.Expires})
}

func (f *fakeMicrosoft) renewSub(w http.ResponseWriter, r *http.Request, _ string) {
	var in struct{ ExpirationDateTime time.Time }
	_ = json.NewDecoder(r.Body).Decode(&in)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subCalls = append(f.subCalls, "PATCH "+r.PathValue("id"))
	s, ok := f.subs[r.PathValue("id")]
	if !ok {
		writeJSON(w, http.StatusNotFound, graphErr("ResourceNotFound", "subscription not found"))
		return
	}
	s.Expires = in.ExpirationDateTime
	writeJSON(w, http.StatusOK, map[string]any{"id": s.ID, "expirationDateTime": s.Expires})
}

func (f *fakeMicrosoft) deleteSub(w http.ResponseWriter, r *http.Request, _ string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subCalls = append(f.subCalls, "DELETE "+r.PathValue("id"))
	delete(f.subs, r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeMicrosoft) subscription(account string) *fakeSub {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.subs {
		if s.Account == account {
			cp := *s
			return &cp
		}
	}
	return nil
}

// event monta um evento como o Graph devolve com Prefer outlook.timezone="UTC".
func event(id, subject string, start time.Time, dur time.Duration, extra map[string]any) map[string]any {
	ev := map[string]any{
		"id":             id,
		"subject":        subject,
		"type":           "singleInstance",
		"isAllDay":       false,
		"isCancelled":    false,
		"showAs":         "busy",
		"start":          map[string]string{"dateTime": start.UTC().Format("2006-01-02T15:04:05.0000000"), "timeZone": "UTC"},
		"end":            map[string]string{"dateTime": start.Add(dur).UTC().Format("2006-01-02T15:04:05.0000000"), "timeZone": "UTC"},
		"location":       map[string]string{"displayName": "Sala 1"},
		"organizer":      map[string]any{"emailAddress": map[string]string{"name": "Carla", "address": "carla@empresa.com"}},
		"responseStatus": map[string]string{"response": "accepted"},
		"webLink":        "https://outlook.office365.com/owa/?itemid=" + id,
	}
	for k, v := range extra {
		ev[k] = v
	}
	return ev
}

func graphErr(code, msg string) map[string]any {
	return map[string]any{"error": map[string]string{"code": code, "message": msg}}
}

func nonNil(v []any) []any {
	if v == nil {
		return []any{}
	}
	return v
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
