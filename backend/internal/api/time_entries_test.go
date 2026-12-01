package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/legacy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alveshm/timetrack/backend/internal/api"
	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/config"
	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/httpserver"
	"github.com/alveshm/timetrack/backend/internal/testdb"
)

func TestMain(m *testing.M) { testdb.Main(m) }

// ---------- Ambiente de teste ----------

// app é a API completa (roteador, login de desenvolvimento, handlers) sobre um
// banco novo. Toda resposta que passa por person.do é conferida contra o
// contrato em api/openapi.yaml.
type app struct {
	t      *testing.T
	pool   *pgxpool.Pool
	srv    *httptest.Server
	router routers.Router
	// clock é o relógio da API (lançamentos e timer); começa agora.
	clock *clock
	// hub alimenta GET /timer/events.
	hub *api.TimerHub
}

// clock é um relógio que o teste avança.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func newApp(t *testing.T) *app {
	t.Helper()
	pool := testdb.New(t)
	logger := testdb.Logger()
	cfg := config.Auth{
		Mode:                    config.AuthModeDev,
		PublicURL:               "http://horas.test",
		SessionIdleTimeout:      time.Hour,
		SessionMaxAge:           24 * time.Hour,
		DefaultOrganizationName: "Empresa",
	}
	a := &app{t: t, pool: pool, clock: &clock{now: time.Now()}}
	a.hub = api.NewTimerHub(pool.Config().ConnConfig, logger)
	hubCtx, stopHub := context.WithCancel(context.Background())
	go a.hub.Run(hubCtx)
	a.srv = httptest.NewServer(httpserver.New(logger,
		api.NewServer(pool, db.New(pool), true,
			api.WithTimeEntries(pool, nil), api.WithTimer(a.hub), api.WithClock(a.clock.Now)),
		auth.New(cfg, pool, logger)))
	t.Cleanup(func() {
		stopHub()
		a.srv.Close()
		<-a.hub.Done()
	})

	spec, err := api.GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	spec.Servers = openapi3.Servers{{URL: a.srv.URL + "/api/v1"}}
	if a.router, err = legacy.NewRouter(spec); err != nil {
		t.Fatal(err)
	}
	return a
}

// person é alguém logado, com cookie de sessão e token anti-CSRF.
type person struct {
	app    *app
	client *http.Client
	me     api.Me
}

func (a *app) login(email string) *person {
	a.t.Helper()
	jar, _ := cookiejar.New(nil)
	p := &person{app: a, client: &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	form := url.Values{"email": {email}, "name": {email}, "return_to": {"/"}}
	res, err := p.client.PostForm(a.srv.URL+"/api/v1/auth/dev-login", form)
	if err != nil {
		a.t.Fatal(err)
	}
	res.Body.Close()
	r := p.do(http.MethodGet, "/me", nil, nil)
	r.want(http.StatusOK)
	r.decode(&p.me)
	return p
}

type response struct {
	t      *testing.T
	status int
	header http.Header
	body   []byte
}

func (r response) want(status int) response {
	r.t.Helper()
	if r.status != status {
		r.t.Fatalf("status %d, esperava %d: %s", r.status, status, r.body)
	}
	return r
}

func (r response) decode(v any) {
	r.t.Helper()
	if err := json.Unmarshal(r.body, v); err != nil {
		r.t.Fatalf("resposta inválida %s: %v", r.body, err)
	}
}

// wantError confere status e código do erro.
func (r response) wantError(status int, code string) response {
	r.t.Helper()
	r.want(status)
	var e struct{ Code string }
	r.decode(&e)
	if e.Code != code {
		r.t.Fatalf("código %q, esperava %q: %s", e.Code, code, r.body)
	}
	return r
}

func (r response) entry() api.TimeEntry {
	r.t.Helper()
	var e api.TimeEntry
	r.decode(&e)
	return e
}

// do faz a requisição (com o token anti-CSRF) e confere a resposta contra o
// contrato OpenAPI: status declarado, corpo e cabeçalhos no formato certo.
func (p *person) do(method, path string, body any, header map[string]string) response {
	t := p.app.t
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, p.app.srv.URL+"/api/v1"+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if p.me.CsrfToken != "" {
		req.Header.Set("X-CSRF-Token", p.me.CsrfToken)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := p.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	p.app.checkContract(req, res, data)
	return response{t: t, status: res.StatusCode, header: res.Header, body: data}
}

func (a *app) checkContract(req *http.Request, res *http.Response, body []byte) {
	a.t.Helper()
	route, params, err := a.router.FindRoute(req)
	if err != nil {
		a.t.Errorf("%s %s fora do contrato: %v", req.Method, req.URL.Path, err)
		return
	}
	in := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{Request: req, PathParams: params, Route: route},
		Status:                 res.StatusCode,
		Header:                 res.Header,
		Options:                &openapi3filter.Options{IncludeResponseStatus: true},
	}
	in.SetBodyBytes(body)
	if err := openapi3filter.ValidateResponse(context.Background(), in); err != nil {
		a.t.Errorf("%s %s respondeu fora do contrato (%d %s): %v", req.Method, req.URL.Path, res.StatusCode, body, err)
	}
	coverage.Lock()
	coverage.ops[fmt.Sprintf("%s %d", route.Operation.OperationID, res.StatusCode)] = true
	coverage.tests[strings.SplitN(a.t.Name(), "/", 2)[0]] = true
	coverage.Unlock()
}

// seed grava uma issue na cópia local do Jira e duas atividades (uma inativa)
// na organização da pessoa.
type seed struct {
	issueKey, otherIssueKey string
	activity, inactive      uuid.UUID
}

func (a *app) seed(org uuid.UUID) seed {
	a.t.Helper()
	ctx := context.Background()
	q := db.New(a.pool)
	for i, key := range []string{"PROJ-1", "PROJ-2"} {
		if _, err := q.UpsertJiraIssue(ctx, db.UpsertJiraIssueParams{
			OrganizationID: org, JiraIssueID: fmt.Sprint(10001 + i), Key: key, Summary: "Issue " + key,
			ProjectKey: "PROJ", ProjectName: "Projeto", IssueType: "Task", StatusCategory: "indeterminate",
			UpdatedAt: time.Now(),
		}); err != nil {
			a.t.Fatal(err)
		}
	}
	act, err := q.CreateActivity(ctx, db.CreateActivityParams{OrganizationID: org, Name: "Treinamento"})
	if err != nil {
		a.t.Fatal(err)
	}
	off, err := q.CreateActivity(ctx, db.CreateActivityParams{OrganizationID: org, Name: "Antiga"})
	if err != nil {
		a.t.Fatal(err)
	}
	if _, err := a.pool.Exec(ctx, "UPDATE activities SET active = false WHERE id = $1", off.ID); err != nil {
		a.t.Fatal(err)
	}
	return seed{issueKey: "PROJ-1", otherIssueKey: "PROJ-2", activity: act.ID, inactive: off.ID}
}

// at é um horário de segunda, 1º de dezembro de 2026, em UTC.
func at(h, m int) time.Time { return time.Date(2026, 12, 1, h, m, 0, 0, time.UTC) }

func newEntry(key string, start, end time.Time) map[string]any {
	return map[string]any{"jiraIssueKey": key, "startedAt": start, "endedAt": end}
}

func week() string {
	return "/time-entries?from=" + url.QueryEscape(at(0, 0).Format(time.RFC3339)) +
		"&to=" + url.QueryEscape(at(0, 0).AddDate(0, 0, 7).Format(time.RFC3339))
}

func (a *app) count(userID uuid.UUID) int {
	a.t.Helper()
	var n int
	if err := a.pool.QueryRow(context.Background(),
		"SELECT count(*) FROM time_entries WHERE user_id = $1 AND deleted_at IS NULL", userID).Scan(&n); err != nil {
		a.t.Fatal(err)
	}
	return n
}

// ---------- Testes ----------

func TestTimeEntryLifecycle(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.com")
	s := a.seed(ana.me.Organization.Id)

	body := newEntry("proj-1", at(9, 0), at(10, 30)) // chave em minúsculas é aceita
	body["description"] = "revisão"
	r := ana.do(http.MethodPost, "/time-entries", body, nil).want(http.StatusCreated)
	e := r.entry()
	if r.header.Get("ETag") != `"1"` || e.Version != 1 {
		t.Fatalf("ETag %q versão %d, esperava \"1\"", r.header.Get("ETag"), e.Version)
	}
	if e.JiraIssue == nil || e.JiraIssue.Key != s.issueKey || e.JiraIssue.Summary != "Issue PROJ-1" || e.Activity != nil {
		t.Fatalf("alvo errado: %+v", e)
	}
	if e.DurationMin == nil || *e.DurationMin != 90 || e.Source != api.Manual || e.Status != api.Draft || e.Description != "revisão" {
		t.Fatalf("lançamento errado: %+v", e)
	}

	var list api.TimeEntryList
	ana.do(http.MethodGet, week(), nil, nil).want(http.StatusOK).decode(&list)
	if len(list.Items) != 1 || list.Items[0].Id != e.Id {
		t.Fatalf("lista: %+v", list)
	}
	r = ana.do(http.MethodGet, "/time-entries/"+e.Id.String(), nil, nil).want(http.StatusOK)
	if r.header.Get("ETag") != `"1"` {
		t.Fatalf("GET ETag %q", r.header.Get("ETag"))
	}

	// Arrastar para 11:00-12:00.
	path := "/time-entries/" + e.Id.String()
	move := map[string]any{"startedAt": at(11, 0), "endedAt": at(12, 0)}
	ana.do(http.MethodPatch, path, move, nil).wantError(http.StatusPreconditionRequired, "if_match_required")
	r = ana.do(http.MethodPatch, path, move, map[string]string{"If-Match": `"1"`}).want(http.StatusOK)
	moved := r.entry()
	if r.header.Get("ETag") != `"2"` || !moved.StartedAt.Equal(at(11, 0)) || *moved.DurationMin != 60 || moved.Description != "revisão" {
		t.Fatalf("PATCH: ETag %q %+v", r.header.Get("ETag"), moved)
	}
	// Outra aba, com a versão velha, não sobrescreve.
	ana.do(http.MethodPatch, path, map[string]any{"description": "x"}, map[string]string{"If-Match": `"1"`}).
		wantError(http.StatusPreconditionFailed, "version_mismatch")

	// Trocar para atividade e depois para outra issue; ETag fraco também vale.
	r = ana.do(http.MethodPatch, path, map[string]any{"activityId": s.activity}, map[string]string{"If-Match": `W/"2"`}).want(http.StatusOK)
	if e := r.entry(); e.Activity == nil || e.Activity.Name != "Treinamento" || e.JiraIssue != nil {
		t.Fatalf("troca para atividade: %+v", e)
	}
	r = ana.do(http.MethodPatch, path, map[string]any{"jiraIssueKey": s.otherIssueKey}, map[string]string{"If-Match": `"3"`}).want(http.StatusOK)
	if e := r.entry(); e.JiraIssue == nil || e.JiraIssue.Key != "PROJ-2" || e.Activity != nil || e.Version != 4 {
		t.Fatalf("troca para issue: %+v", e)
	}

	ana.do(http.MethodDelete, path, nil, map[string]string{"If-Match": `"3"`}).wantError(http.StatusPreconditionFailed, "version_mismatch")
	ana.do(http.MethodDelete, path, nil, map[string]string{"If-Match": `"4"`}).want(http.StatusNoContent)
	ana.do(http.MethodGet, path, nil, nil).wantError(http.StatusNotFound, "not_found")
	ana.do(http.MethodDelete, path, nil, nil).wantError(http.StatusNotFound, "not_found")
	ana.do(http.MethodGet, week(), nil, nil).want(http.StatusOK).decode(&list)
	if len(list.Items) != 0 {
		t.Fatalf("lista depois de excluir: %+v", list)
	}

	// O horário liberado pode ser lançado de novo; DELETE sem If-Match também vale.
	e = ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(11, 0), at(12, 0)), nil).want(http.StatusCreated).entry()
	ana.do(http.MethodDelete, "/time-entries/"+e.Id.String(), nil, nil).want(http.StatusNoContent)
}

func TestTimeEntryValidation(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.com")
	s := a.seed(ana.me.Organization.Id)

	bad := map[string]map[string]any{
		"sem alvo":          {"startedAt": at(9, 0), "endedAt": at(10, 0)},
		"dois alvos":        {"jiraIssueKey": s.issueKey, "activityId": s.activity, "startedAt": at(9, 0), "endedAt": at(10, 0)},
		"fim antes":         newEntry(s.issueKey, at(10, 0), at(9, 0)),
		"vazio":             newEntry(s.issueKey, at(10, 0), at(10, 0)),
		"mais de 24 h":      newEntry(s.issueKey, at(0, 0), at(0, 0).Add(25*time.Hour)),
		"chave inválida":    newEntry("PROJ 1", at(9, 0), at(10, 0)),
		"descrição longa":   {"jiraIssueKey": s.issueKey, "startedAt": at(9, 0), "endedAt": at(10, 0), "description": strings.Repeat("a", 2001)},
		"sem fim":           {"jiraIssueKey": s.issueKey, "startedAt": at(9, 0)},
		"horário inválido":  {"jiraIssueKey": s.issueKey, "startedAt": "ontem", "endedAt": at(10, 0)},
		"atividade não-uid": {"activityId": "x", "startedAt": at(9, 0), "endedAt": at(10, 0)},
	}
	for name, body := range bad {
		if r := ana.do(http.MethodPost, "/time-entries", body, nil); r.status != http.StatusBadRequest {
			t.Errorf("%s: status %d, esperava 400: %s", name, r.status, r.body)
		}
	}

	ana.do(http.MethodPost, "/time-entries", newEntry("NOPE-9", at(9, 0), at(10, 0)), nil).
		wantError(http.StatusUnprocessableEntity, "jira_issue_unknown")
	for id, code := range map[uuid.UUID]string{uuid.New(): "activity_unknown", s.inactive: "activity_inactive"} {
		ana.do(http.MethodPost, "/time-entries", map[string]any{"activityId": id, "startedAt": at(9, 0), "endedAt": at(10, 0)}, nil).
			wantError(http.StatusUnprocessableEntity, code)
	}
	// Atividade de outra organização não serve.
	org2, err := db.New(a.pool).CreateOrganization(context.Background(), db.CreateOrganizationParams{Name: "Outra", DefaultTimezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.New(a.pool).CreateActivity(context.Background(), db.CreateActivityParams{OrganizationID: org2.ID, Name: "Deles"})
	if err != nil {
		t.Fatal(err)
	}
	ana.do(http.MethodPost, "/time-entries", map[string]any{"activityId": other.ID, "startedAt": at(9, 0), "endedAt": at(10, 0)}, nil).
		wantError(http.StatusUnprocessableEntity, "activity_unknown")

	// Intervalo da lista.
	q := func(from, to time.Time) string {
		return "/time-entries?from=" + url.QueryEscape(from.Format(time.RFC3339)) + "&to=" + url.QueryEscape(to.Format(time.RFC3339))
	}
	ana.do(http.MethodGet, q(at(10, 0), at(9, 0)), nil, nil).wantError(http.StatusBadRequest, "invalid_request")
	ana.do(http.MethodGet, q(at(0, 0), at(0, 0).AddDate(0, 0, 63)), nil, nil).wantError(http.StatusBadRequest, "invalid_request")
	ana.do(http.MethodGet, "/time-entries", nil, nil).want(http.StatusBadRequest)

	// PATCH com os dois alvos, ou que deixa o bloco inválido.
	e := ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(9, 0), at(10, 0)), nil).want(http.StatusCreated).entry()
	path := "/time-entries/" + e.Id.String()
	ifMatch := map[string]string{"If-Match": `"1"`}
	ana.do(http.MethodPatch, path, map[string]any{"jiraIssueKey": s.issueKey, "activityId": s.activity}, ifMatch).
		wantError(http.StatusBadRequest, "invalid_request")
	ana.do(http.MethodPatch, path, map[string]any{"startedAt": at(10, 0)}, ifMatch).wantError(http.StatusBadRequest, "invalid_request")
	ana.do(http.MethodPatch, path, map[string]any{"jiraIssueKey": "NOPE-1"}, ifMatch).wantError(http.StatusUnprocessableEntity, "jira_issue_unknown")
	ana.do(http.MethodPatch, path, map[string]any{"activityId": s.inactive}, ifMatch).wantError(http.StatusUnprocessableEntity, "activity_inactive")
	// Nada disso mudou o lançamento.
	if got := ana.do(http.MethodGet, path, nil, nil).want(http.StatusOK).entry(); got.Version != 1 {
		t.Fatalf("pedidos recusados mudaram o lançamento: %+v", got)
	}
}

func TestTimeEntriesDoNotOverlap(t *testing.T) {
	a := newApp(t)
	ana, bia := a.login("ana@empresa.com"), a.login("bia@empresa.com")
	s := a.seed(ana.me.Organization.Id)

	first := ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(9, 0), at(10, 0)), nil).want(http.StatusCreated).entry()
	ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(9, 30), at(10, 30)), nil).wantError(http.StatusConflict, "overlap")
	ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(8, 0), at(11, 0)), nil).wantError(http.StatusConflict, "overlap")
	// Encostar no fim do outro bloco pode.
	second := ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(10, 0), at(11, 0)), nil).want(http.StatusCreated).entry()
	// Arrastar um bloco por cima do outro não pode.
	ana.do(http.MethodPatch, "/time-entries/"+second.Id.String(), map[string]any{"startedAt": at(9, 45)},
		map[string]string{"If-Match": `"1"`}).wantError(http.StatusConflict, "overlap")
	// Mexer num bloco sem sair do lugar dele pode.
	ana.do(http.MethodPatch, "/time-entries/"+first.Id.String(), map[string]any{"startedAt": at(9, 15)},
		map[string]string{"If-Match": `"1"`}).want(http.StatusOK)
	// Outra pessoa pode lançar no mesmo horário.
	bia.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(9, 0), at(10, 0)), nil).want(http.StatusCreated)
}

func TestPeopleOnlyTouchTheirOwnTimeEntries(t *testing.T) {
	a := newApp(t)
	ana, bia := a.login("ana@empresa.com"), a.login("bia@empresa.com")
	s := a.seed(ana.me.Organization.Id)

	e := ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(9, 0), at(10, 0)), nil).want(http.StatusCreated).entry()
	path := "/time-entries/" + e.Id.String()

	var list api.TimeEntryList
	bia.do(http.MethodGet, week(), nil, nil).want(http.StatusOK).decode(&list)
	if len(list.Items) != 0 {
		t.Fatalf("a Bia viu lançamentos da Ana: %+v", list)
	}
	bia.do(http.MethodGet, path, nil, nil).wantError(http.StatusNotFound, "not_found")
	bia.do(http.MethodPatch, path, map[string]any{"description": "invadido"}, map[string]string{"If-Match": "*"}).
		wantError(http.StatusNotFound, "not_found")
	bia.do(http.MethodDelete, path, nil, nil).wantError(http.StatusNotFound, "not_found")

	if got := ana.do(http.MethodGet, path, nil, nil).want(http.StatusOK).entry(); got.Description != "" || got.Version != 1 {
		t.Fatalf("o lançamento da Ana mudou: %+v", got)
	}

	// Sem sessão, 401; sem o token anti-CSRF, 403.
	anon := &person{app: a, client: http.DefaultClient}
	anon.do(http.MethodGet, week(), nil, nil).want(http.StatusUnauthorized)
	noCSRF := *ana
	noCSRF.me.CsrfToken = ""
	noCSRF.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(12, 0), at(13, 0)), nil).wantError(http.StatusForbidden, "csrf")
}

func TestTimeEntryIdempotency(t *testing.T) {
	a := newApp(t)
	ana, bia := a.login("ana@empresa.com"), a.login("bia@empresa.com")
	s := a.seed(ana.me.Organization.Id)
	key := map[string]string{"Idempotency-Key": "form-123"}

	body := newEntry(s.issueKey, at(9, 0), at(10, 0))
	first := ana.do(http.MethodPost, "/time-entries", body, key).want(http.StatusCreated).entry()
	// Mesma chave e mesmo pedido (chave da issue em outra caixa conta como igual).
	again := newEntry(strings.ToLower(s.issueKey), at(9, 0), at(10, 0))
	r := ana.do(http.MethodPost, "/time-entries", again, key).want(http.StatusCreated)
	if r.entry().Id != first.Id || r.header.Get("ETag") != `"1"` {
		t.Fatalf("repetição criou outro lançamento: %s", r.body)
	}
	// Mesma chave, outro pedido.
	ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(11, 0), at(12, 0)), key).
		wantError(http.StatusUnprocessableEntity, "idempotency_key_reused")
	// Mesma chave em outra operação.
	ana.do(http.MethodPost, "/time-entries/bulk", map[string]any{"items": []any{body}}, key).
		wantError(http.StatusUnprocessableEntity, "idempotency_key_reused")
	// A chave é por pessoa: a Bia pode usar a mesma.
	bia.do(http.MethodPost, "/time-entries", body, key).want(http.StatusCreated)
	if n := a.count(ana.me.Id); n != 1 {
		t.Fatalf("a Ana tem %d lançamentos, esperava 1", n)
	}

	// Um pedido que falhou não fica guardado: corrigido o problema, a mesma chave cria.
	retry := map[string]string{"Idempotency-Key": "retry-1"}
	conflicting := newEntry(s.issueKey, at(9, 30), at(10, 30))
	ana.do(http.MethodPost, "/time-entries", conflicting, retry).wantError(http.StatusConflict, "overlap")
	ana.do(http.MethodDelete, "/time-entries/"+first.Id.String(), nil, nil).want(http.StatusNoContent)
	ana.do(http.MethodPost, "/time-entries", conflicting, retry).want(http.StatusCreated)

	// Chave vencida (mais de 24 h) vale como nova.
	if _, err := a.pool.Exec(context.Background(),
		"UPDATE idempotency_keys SET created_at = now() - interval '25 hours' WHERE key = 'form-123'"); err != nil {
		t.Fatal(err)
	}
	ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(14, 0), at(15, 0)), key).want(http.StatusCreated)

	// Cliques simultâneos com a mesma chave criam um lançamento só.
	const n = 8
	results := make([]response, n)
	var wg sync.WaitGroup
	conc := map[string]string{"Idempotency-Key": "duplo-clique"}
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(16, 0), at(17, 0)), conc)
		}()
	}
	wg.Wait()
	ids := make([]uuid.UUID, n)
	for i, r := range results {
		ids[i] = r.want(http.StatusCreated).entry().Id
	}
	for _, id := range ids {
		if id != ids[0] {
			t.Fatalf("pedidos simultâneos devolveram lançamentos diferentes: %v", ids)
		}
	}
	if n := a.count(ana.me.Id); n != 3 {
		t.Fatalf("a Ana tem %d lançamentos, esperava 3", n)
	}
}

func TestBulkCreateIsAllOrNothing(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.com")
	s := a.seed(ana.me.Organization.Id)

	items := []any{
		newEntry(s.issueKey, at(9, 0), at(10, 0)),
		map[string]any{"activityId": s.activity, "startedAt": at(10, 0), "endedAt": at(11, 0), "description": "curso"},
		newEntry(s.otherIssueKey, at(13, 0), at(14, 0)),
	}
	key := map[string]string{"Idempotency-Key": "copiar-semana"}
	var list api.TimeEntryList
	ana.do(http.MethodPost, "/time-entries/bulk", map[string]any{"items": items}, key).want(http.StatusCreated).decode(&list)
	if len(list.Items) != 3 || list.Items[1].Activity == nil || list.Items[2].JiraIssue.Key != "PROJ-2" {
		t.Fatalf("lote: %+v", list)
	}
	var replay api.TimeEntryList
	ana.do(http.MethodPost, "/time-entries/bulk", map[string]any{"items": items}, key).want(http.StatusCreated).decode(&replay)
	if replay.Items[0].Id != list.Items[0].Id || a.count(ana.me.Id) != 3 {
		t.Fatalf("repetição do lote criou de novo")
	}

	wantIndex := func(r response, status int, code string, index int) {
		t.Helper()
		r.wantError(status, code)
		var e api.BulkError
		r.decode(&e)
		if e.Index == nil || *e.Index != index {
			t.Fatalf("index %v, esperava %d: %s", e.Index, index, r.body)
		}
	}
	// O 2º item se sobrepõe ao 1º do mesmo lote; nada é criado.
	clash := []any{newEntry(s.issueKey, at(15, 0), at(16, 0)), newEntry(s.issueKey, at(15, 30), at(16, 30))}
	wantIndex(ana.do(http.MethodPost, "/time-entries/bulk", map[string]any{"items": clash}, nil), http.StatusConflict, "overlap", 1)
	unknown := []any{newEntry(s.issueKey, at(15, 0), at(16, 0)), newEntry("NOPE-1", at(16, 0), at(17, 0))}
	wantIndex(ana.do(http.MethodPost, "/time-entries/bulk", map[string]any{"items": unknown}, nil), http.StatusUnprocessableEntity, "jira_issue_unknown", 1)
	invalidItems := []any{newEntry(s.issueKey, at(15, 0), at(16, 0)), newEntry(s.issueKey, at(16, 0), at(15, 0))}
	wantIndex(ana.do(http.MethodPost, "/time-entries/bulk", map[string]any{"items": invalidItems}, nil), http.StatusBadRequest, "invalid_request", 1)
	if n := a.count(ana.me.Id); n != 3 {
		t.Fatalf("lotes recusados criaram lançamentos: %d", n)
	}

	ana.do(http.MethodPost, "/time-entries/bulk", map[string]any{"items": []any{}}, nil).wantError(http.StatusBadRequest, "invalid_request")
	big := make([]any, 201)
	for i := range big {
		big[i] = newEntry(s.issueKey, at(0, 0).AddDate(0, 1, 0).Add(time.Duration(i)*time.Hour), at(0, 0).AddDate(0, 1, 0).Add(time.Duration(i)*time.Hour+time.Minute))
	}
	ana.do(http.MethodPost, "/time-entries/bulk", map[string]any{"items": big}, nil).wantError(http.StatusBadRequest, "invalid_request")
}

func TestApprovedEntriesAndRunningTimer(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.com")
	s := a.seed(ana.me.Organization.Id)
	ctx := context.Background()

	approved := ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(8, 0), at(9, 0)), nil).want(http.StatusCreated).entry()
	if _, err := a.pool.Exec(ctx, "UPDATE time_entries SET status = 'approved' WHERE id = $1", approved.Id); err != nil {
		t.Fatal(err)
	}
	// O UPDATE acima subiu a versão para 2.
	path := "/time-entries/" + approved.Id.String()
	ana.do(http.MethodPatch, path, map[string]any{"description": "x"}, map[string]string{"If-Match": `"2"`}).wantError(http.StatusConflict, "locked")
	ana.do(http.MethodDelete, path, nil, nil).wantError(http.StatusConflict, "locked")

	// Um timer rodando desde as 10:00 (o M09 cria pelo /timer).
	timer, err := db.New(a.pool).CreateTimeEntry(ctx, db.CreateTimeEntryParams{
		OrganizationID: ana.me.Organization.Id, UserID: ana.me.Id, JiraIssueID: ptr("10001"),
		StartedAt: at(10, 0), Source: "timer",
	})
	if err != nil {
		t.Fatal(err)
	}
	var list api.TimeEntryList
	ana.do(http.MethodGet, week(), nil, nil).want(http.StatusOK).decode(&list)
	if len(list.Items) != 2 || list.Items[1].EndedAt != nil || list.Items[1].DurationMin != nil || list.Items[1].Source != api.Timer {
		t.Fatalf("timer na lista: %s", mustJSON(list))
	}
	tpath := "/time-entries/" + timer.ID.String()
	ana.do(http.MethodPatch, tpath, map[string]any{"endedAt": at(11, 0)}, map[string]string{"If-Match": `"1"`}).
		wantError(http.StatusConflict, "timer_running")
	// Trocar a issue do timer rodando pode.
	r := ana.do(http.MethodPatch, tpath, map[string]any{"jiraIssueKey": s.otherIssueKey}, map[string]string{"If-Match": `"1"`}).want(http.StatusOK)
	if e := r.entry(); e.JiraIssue.Key != "PROJ-2" || e.EndedAt != nil {
		t.Fatalf("timer depois do PATCH: %+v", e)
	}
	// Nada pode ser lançado depois do início do timer.
	ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(12, 0), at(13, 0)), nil).wantError(http.StatusConflict, "overlap")
	ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(9, 0), at(10, 0)), nil).want(http.StatusCreated)
}

// TestContractCoverage confere que cada resposta que o contrato declara para
// /time-entries e /timer apareceu em algum teste acima (e passou pela validação do
// contrato). Roda por último; com -run parcial, é pulado.
func TestContractCoverage(t *testing.T) {
	coverage.Lock()
	defer coverage.Unlock()
	for _, name := range scenarios {
		if !coverage.tests[name] {
			t.Skipf("%s não rodou nesta execução", name)
		}
	}
	spec, err := api.GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	var missing []string
	for path, item := range spec.Paths.Map() {
		if !strings.HasPrefix(path, "/time-entries") && !strings.HasPrefix(path, "/timer") {
			continue
		}
		for _, op := range item.Operations() {
			for status := range op.Responses.Map() {
				// 401 e 403 vêm do middleware, iguais em todas as rotas; um de cada basta.
				if (status == "401" && op.OperationID != "listTimeEntries") ||
					(status == "403" && op.OperationID != "createTimeEntry") {
					continue
				}
				if !coverage.ops[op.OperationID+" "+status] {
					missing = append(missing, op.OperationID+" "+status)
				}
			}
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("respostas do contrato sem teste: %v", missing)
	}
}

var scenarios = []string{
	"TestTimeEntryLifecycle", "TestTimeEntryValidation", "TestTimeEntriesDoNotOverlap",
	"TestPeopleOnlyTouchTheirOwnTimeEntries", "TestTimeEntryIdempotency",
	"TestBulkCreateIsAllOrNothing", "TestApprovedEntriesAndRunningTimer",
	"TestTimerPlayPauseSwitchStop", "TestTimerValidation", "TestTimerIsPerPerson",
	"TestTimerEventsReachEveryTab", "TestForgottenTimer",
}

// coverage junta, de todos os testes, as respostas vistas por operação.
var coverage = struct {
	sync.Mutex
	ops   map[string]bool // "operationId status"
	tests map[string]bool
}{ops: map[string]bool{}, tests: map[string]bool{}}

func ptr[T any](v T) *T { return &v }

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
