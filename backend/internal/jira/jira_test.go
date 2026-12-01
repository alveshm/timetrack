package jira_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alveshm/timetrack/backend/internal/api"
	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/config"
	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/httpserver"
	"github.com/alveshm/timetrack/backend/internal/jira"
	"github.com/alveshm/timetrack/backend/internal/testdb"
)

func TestMain(m *testing.M) { testdb.Main(m) }

// app é a API completa com login de desenvolvimento e o Jira apontando para
// a Atlassian falsa.
type app struct {
	t    *testing.T
	pool *pgxpool.Pool
	srv  *httptest.Server
	fake *fakeAtlassian
	jira *jira.Service
	cfg  config.Jira
}

func newApp(t *testing.T, tweak func(*config.Jira)) *app {
	t.Helper()
	a := &app{t: t, pool: testdb.New(t), fake: newFakeAtlassian(t)}
	a.cfg = config.Jira{
		Enabled:      true,
		ClientID:     "jira-app",
		ClientSecret: "jira-secret",
		AuthURL:      a.fake.srv.URL,
		APIURL:       a.fake.srv.URL,
		CallbackURL:  "http://horas.test/api/v1/integrations/jira/callback",
		TokenKeys:    [][]byte{[]byte("0123456789abcdef0123456789abcdef")},
		RateLimit:    1000,
		RateBurst:    100,
	}
	if tweak != nil {
		tweak(&a.cfg)
	}
	logger := testdb.Logger()
	svc, err := jira.NewService(a.cfg, a.pool, logger)
	if err != nil {
		t.Fatal(err)
	}
	a.jira = svc
	authCfg := config.Auth{
		PasswordLogin:           true,
		SignupEnabled:           true,
		PublicURL:               "http://horas.test",
		SessionIdleTimeout:      time.Hour,
		SessionMaxAge:           24 * time.Hour,
		DefaultOrganizationName: "Empresa",
	}
	a.srv = httptest.NewServer(httpserver.New(logger,
		api.NewServer(a.pool, db.New(a.pool), true).WithJira(svc),
		auth.New(authCfg, a.pool, logger),
		svc))
	t.Cleanup(a.srv.Close)
	return a
}

type browser struct {
	t      *testing.T
	app    *app
	client *http.Client
	me     api.Me
}

// login cria uma conta com e-mail e senha (que já entra) e lê /me.
func (a *app) login(email string) *browser {
	a.t.Helper()
	jar, _ := cookiejar.New(nil)
	b := &browser{t: a.t, app: a, client: &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	body := `{"email":"` + email + `","name":"` + email + `","password":"senha-de-teste"}`
	res := b.do(http.MethodPost, "/api/v1/auth/signup", strings.NewReader(body),
		map[string]string{"Content-Type": "application/json"})
	if res.StatusCode != http.StatusCreated {
		a.t.Fatalf("signup: %d", res.StatusCode)
	}
	b.decode(b.do(http.MethodGet, "/api/v1/me", nil, nil), http.StatusOK, &b.me)
	return b
}

func (b *browser) do(method, path string, body io.Reader, header map[string]string) *http.Response {
	b.t.Helper()
	req, err := http.NewRequest(method, b.app.srv.URL+path, body)
	if err != nil {
		b.t.Fatal(err)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := b.client.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { res.Body.Close() })
	return res
}

func (b *browser) csrf() map[string]string { return map[string]string{auth.CSRFHeader: b.me.CsrfToken} }

func (b *browser) decode(res *http.Response, want int, out any) {
	b.t.Helper()
	if res.StatusCode != want {
		body, _ := io.ReadAll(res.Body)
		b.t.Fatalf("%s %s: status %d (quer %d): %s", res.Request.Method, res.Request.URL.Path, res.StatusCode, want, body)
	}
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			b.t.Fatal(err)
		}
	}
}

func (b *browser) status() api.JiraConnection {
	b.t.Helper()
	var c api.JiraConnection
	b.decode(b.do(http.MethodGet, "/api/v1/integrations/jira", nil, nil), http.StatusOK, &c)
	return c
}

func (b *browser) verify(want int) api.JiraConnection {
	b.t.Helper()
	var c api.JiraConnection
	b.decode(b.do(http.MethodPost, "/api/v1/integrations/jira/verify", nil, b.csrf()), want, &c)
	return c
}

// startConnect abre a rota de conexão e devolve o state que foi para a Atlassian.
func (b *browser) startConnect(returnTo string) string {
	b.t.Helper()
	res := b.do(http.MethodGet, jira.ConnectPath+"?return_to="+url.QueryEscape(returnTo), nil, nil)
	loc, err := url.Parse(location(b.t, res))
	if err != nil {
		b.t.Fatal(err)
	}
	q := loc.Query()
	if !strings.HasPrefix(loc.String(), b.app.fake.srv.URL+"/authorize") ||
		q.Get("client_id") != "jira-app" || q.Get("audience") != "api.atlassian.com" ||
		q.Get("prompt") != "consent" || q.Get("response_type") != "code" ||
		q.Get("redirect_uri") != "http://horas.test/api/v1/integrations/jira/callback" ||
		!strings.Contains(q.Get("scope"), "offline_access") || q.Get("state") == "" {
		b.t.Fatalf("redirecionamento inesperado: %s", loc)
	}
	return q.Get("state")
}

func (b *browser) callback(state, code string) string {
	b.t.Helper()
	return location(b.t, b.do(http.MethodGet, "/api/v1/integrations/jira/callback?"+url.Values{"state": {state}, "code": {code}}.Encode(), nil, nil))
}

// connect faz o caminho completo com a conta Atlassian dada.
func (b *browser) connect(account string) string {
	b.t.Helper()
	state := b.startConnect("/integracoes")
	code := "code-" + uuid.NewString()
	b.app.fake.issueCode(code, account)
	return b.callback(state, code)
}

func location(t *testing.T, res *http.Response) string {
	t.Helper()
	if res.StatusCode != http.StatusSeeOther && res.StatusCode != http.StatusFound {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("esperava redirecionamento, veio %d: %s", res.StatusCode, body)
	}
	return res.Header.Get("Location")
}

func TestConnectAndDisconnect(t *testing.T) {
	a := newApp(t, nil)
	ana := a.login("ana@empresa.com")

	if c := ana.status(); c.Status != api.NotConnected || c.ConnectUrl != jira.ConnectPath || c.Site != nil {
		t.Fatalf("antes de conectar: %+v", c)
	}
	if got := ana.connect("acc-ana"); got != "/integracoes?jira=connected" {
		t.Fatalf("depois do callback foi para %q", got)
	}

	c := ana.status()
	if c.Status != api.Connected || c.Site == nil || c.Site.Id != "cloud-1" || c.Site.Url != "https://empresa.atlassian.net" ||
		c.Account == nil || c.Account.AccountId != "acc-ana" || c.Account.DisplayName != "Nome acc-ana" || c.ConnectedAt == nil {
		t.Fatalf("conectado: %+v", c)
	}

	ctx := context.Background()
	q := db.New(a.pool)
	row, err := q.GetIntegrationConnection(ctx, db.GetIntegrationConnectionParams{UserID: ana.me.Id, Provider: jira.Provider})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(row.AccessTokenEnc), "at-") || strings.Contains(string(row.RefreshTokenEnc), "rt-") {
		t.Fatal("tokens gravados sem cifrar")
	}
	if len(row.Scopes) == 0 {
		t.Fatal("escopos não gravados")
	}
	user, _ := q.GetUser(ctx, ana.me.Id)
	if user.JiraAccountID == nil || *user.JiraAccountID != "acc-ana" {
		t.Fatalf("jira_account_id = %v", user.JiraAccountID)
	}
	org, _ := q.GetOrganization(ctx, ana.me.Organization.Id)
	if org.JiraCloudID == nil || *org.JiraCloudID != "cloud-1" {
		t.Fatalf("jira_cloud_id da organização = %v", org.JiraCloudID)
	}

	// O teste de conexão chama o Jira de verdade (o falso).
	if c := ana.verify(http.StatusOK); c.Status != api.Connected {
		t.Fatalf("verify: %+v", c)
	}

	// Desconectar exige o token anti-CSRF.
	if res := ana.do(http.MethodDelete, "/api/v1/integrations/jira", nil, nil); res.StatusCode != http.StatusForbidden {
		t.Fatalf("DELETE sem CSRF = %d", res.StatusCode)
	}
	ana.decode(ana.do(http.MethodDelete, "/api/v1/integrations/jira", nil, ana.csrf()), http.StatusNoContent, nil)
	if c := ana.status(); c.Status != api.NotConnected {
		t.Fatalf("depois de desconectar: %+v", c)
	}
	// De novo não é erro.
	ana.decode(ana.do(http.MethodDelete, "/api/v1/integrations/jira", nil, ana.csrf()), http.StatusNoContent, nil)
	var verifyErr api.Error
	ana.decode(ana.do(http.MethodPost, "/api/v1/integrations/jira/verify", nil, ana.csrf()), http.StatusConflict, &verifyErr)
	if verifyErr.Code != "jira_not_connected" {
		t.Fatalf("verify desconectado: %+v", verifyErr)
	}

	var audits int
	if err := a.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE entity = 'integration_connection' AND actor_id = $1`, ana.me.Id).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != 2 {
		t.Fatalf("auditoria: %d linhas, quer 2 (connect e disconnect)", audits)
	}

	// Reconectar funciona.
	if got := ana.connect("acc-ana"); got != "/integracoes?jira=connected" {
		t.Fatalf("reconectar: %q", got)
	}
}

// Uma pessoa não vê, não usa e não apaga a conexão de outra.
func TestIsolationBetweenPeople(t *testing.T) {
	a := newApp(t, nil)
	ana := a.login("ana@empresa.com")
	bia := a.login("bia@empresa.com")

	// Bia não consegue terminar a conexão começada pela Ana.
	state := ana.startConnect("/")
	a.fake.issueCode("code-x", "acc-bia")
	if got := bia.callback(state, "code-x"); got != "/?jira_error=state" {
		t.Fatalf("callback com state de outra pessoa foi para %q", got)
	}
	// E o state foi consumido: nem a Ana usa de novo.
	if got := ana.callback(state, "code-x"); got != "/?jira_error=state" {
		t.Fatalf("state reutilizado foi para %q", got)
	}

	ana.connect("acc-ana")
	if c := bia.status(); c.Status != api.NotConnected {
		t.Fatalf("Bia enxerga a conexão da Ana: %+v", c)
	}
	bia.decode(bia.do(http.MethodDelete, "/api/v1/integrations/jira", nil, bia.csrf()), http.StatusNoContent, nil)
	if c := ana.status(); c.Status != api.Connected {
		t.Fatalf("o DELETE da Bia mexeu na Ana: %+v", c)
	}
	if _, err := a.jira.Client(context.Background(), bia.me.Id); !errors.Is(err, jira.ErrNotConnected) {
		t.Fatalf("Client da Bia = %v, quer ErrNotConnected", err)
	}

	// A mesma conta Atlassian não liga a duas pessoas.
	if got := bia.connect("acc-ana"); got != "/integracoes?jira_error=account_taken" {
		t.Fatalf("conta repetida foi para %q", got)
	}
}

func TestRefreshRotatesTokensOnce(t *testing.T) {
	a := newApp(t, nil)
	ana := a.login("ana@empresa.com")
	ana.connect("acc-ana")
	ctx := context.Background()

	expire := func() {
		if _, err := a.pool.Exec(ctx, `UPDATE integration_connections SET access_expires_at = now() - interval '1 minute'`); err != nil {
			t.Fatal(err)
		}
	}
	expire()

	// Várias requisições ao mesmo tempo com o token vencido: uma renova, as
	// outras reaproveitam (o refresh token antigo deixaria de valer).
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := a.jira.Client(ctx, ana.me.Id)
			if err == nil {
				_, err = c.Myself(ctx)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := a.fake.refreshCount(); n != 1 {
		t.Fatalf("renovações = %d, quer 1", n)
	}

	// Vence de novo: renova com o refresh token novo.
	expire()
	if c := ana.verify(http.StatusOK); c.Status != api.Connected {
		t.Fatalf("verify: %+v", c)
	}
	if n := a.fake.refreshCount(); n != 2 {
		t.Fatalf("renovações = %d, quer 2", n)
	}
}

func TestUnauthorizedTokenIsRefreshedOnce(t *testing.T) {
	a := newApp(t, nil)
	ana := a.login("ana@empresa.com")
	ana.connect("acc-ana")

	// A Atlassian derruba o access token antes do prazo, mas o refresh vale.
	a.fake.mu.Lock()
	a.fake.access = map[string]string{}
	a.fake.mu.Unlock()

	if c := ana.verify(http.StatusOK); c.Status != api.Connected {
		t.Fatalf("verify: %+v", c)
	}
	if n := a.fake.refreshCount(); n != 1 {
		t.Fatalf("renovações = %d, quer 1", n)
	}
}

func TestRevokedAccessNeedsReauth(t *testing.T) {
	a := newApp(t, nil)
	ana := a.login("ana@empresa.com")
	ana.connect("acc-ana")

	a.fake.revokeAll()
	c := ana.verify(http.StatusOK)
	if c.Status != api.NeedsReauth || c.LastError == nil || !strings.Contains(*c.LastError, "invalid_grant") {
		t.Fatalf("depois de revogar: %+v", c)
	}
	if c := ana.status(); c.Status != api.NeedsReauth || c.Site == nil {
		t.Fatalf("status gravado: %+v", c)
	}
	if _, err := a.jira.Client(context.Background(), ana.me.Id); !errors.Is(err, jira.ErrNeedsReauth) {
		t.Fatalf("Client = %v, quer ErrNeedsReauth", err)
	}
	// Conectar de novo volta a funcionar.
	ana.connect("acc-ana")
	if c := ana.verify(http.StatusOK); c.Status != api.Connected {
		t.Fatalf("depois de reconectar: %+v", c)
	}
}

func TestRetriesWhenThrottled(t *testing.T) {
	a := newApp(t, nil)
	ana := a.login("ana@empresa.com")
	ana.connect("acc-ana")
	ctx := context.Background()

	a.fake.mu.Lock()
	a.fake.throttle = 2
	a.fake.mu.Unlock()
	c, err := a.jira.Client(ctx, ana.me.Id)
	if err != nil {
		t.Fatal(err)
	}
	u, err := c.Myself(ctx)
	if err != nil || u.AccountID != "acc-ana" {
		t.Fatalf("Myself = %+v, %v", u, err)
	}
	a.fake.mu.Lock()
	calls := a.fake.myselfCalls
	a.fake.mu.Unlock()
	if calls != 3 {
		t.Fatalf("chamadas = %d, quer 3 (duas com 429)", calls)
	}

	// Sempre 429: desiste com o erro do Jira.
	a.fake.mu.Lock()
	a.fake.throttle = 100
	a.fake.mu.Unlock()
	_, err = c.Myself(ctx)
	var apiErr *jira.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("erro = %v, quer 429", err)
	}
}

func TestRateLimitPerPerson(t *testing.T) {
	a := newApp(t, func(c *config.Jira) { c.RateLimit, c.RateBurst = 20, 1 })
	ana := a.login("ana@empresa.com")
	ana.connect("acc-ana")
	ctx := context.Background()
	c, err := a.jira.Client(ctx, ana.me.Id)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for range 5 {
		if _, err := c.Myself(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// 5 chamadas a 20/s com rajada 1: pelo menos ~200 ms.
	if d := time.Since(start); d < 150*time.Millisecond {
		t.Fatalf("5 chamadas em %v: o limite não segurou", d)
	}
}

func TestSiteSelection(t *testing.T) {
	two := []map[string]any{
		{"id": "cloud-1", "url": "https://empresa.atlassian.net", "name": "empresa", "scopes": []string{"read:jira-work"}},
		{"id": "cloud-2", "url": "https://outra.atlassian.net", "name": "outra", "scopes": []string{"read:jira-work"}},
	}

	t.Run("vários sites sem JIRA_SITE_URL", func(t *testing.T) {
		a := newApp(t, nil)
		a.fake.sites = two
		if got := a.login("ana@empresa.com").connect("acc-ana"); got != "/integracoes?jira_error=multiple_sites" {
			t.Fatalf("foi para %q", got)
		}
	})

	t.Run("JIRA_SITE_URL escolhe", func(t *testing.T) {
		a := newApp(t, func(c *config.Jira) { c.SiteURL = "https://outra.atlassian.net" })
		a.fake.sites = two
		ana := a.login("ana@empresa.com")
		ana.connect("acc-ana")
		if c := ana.status(); c.Site == nil || c.Site.Id != "cloud-2" {
			t.Fatalf("site: %+v", c.Site)
		}
	})

	t.Run("a organização fica no primeiro site", func(t *testing.T) {
		a := newApp(t, nil)
		a.login("ana@empresa.com").connect("acc-ana")
		// A conta da Bia só enxerga outro site.
		a.fake.sites = two[1:]
		if got := a.login("bia@empresa.com").connect("acc-bia"); got != "/integracoes?jira_error=wrong_site" {
			t.Fatalf("foi para %q", got)
		}
	})

	t.Run("sem site com Jira", func(t *testing.T) {
		a := newApp(t, nil)
		a.fake.sites = []map[string]any{{"id": "c", "url": "https://conf.atlassian.net", "name": "c", "scopes": []string{"read:confluence"}}}
		if got := a.login("ana@empresa.com").connect("acc-ana"); got != "/integracoes?jira_error=no_site" {
			t.Fatalf("foi para %q", got)
		}
	})
}

func TestConsentDeniedAndBadReturnTo(t *testing.T) {
	a := newApp(t, nil)
	ana := a.login("ana@empresa.com")

	state := ana.startConnect("//mal.example")
	got := location(t, ana.do(http.MethodGet, "/api/v1/integrations/jira/callback?state="+state+"&error=access_denied", nil, nil))
	if got != "/?jira_error=denied" {
		t.Fatalf("recusa foi para %q", got)
	}
}

func TestNotConfigured(t *testing.T) {
	a := newApp(t, func(c *config.Jira) { *c = config.Jira{} })
	ana := a.login("ana@empresa.com")
	if c := ana.status(); c.Status != api.NotConfigured {
		t.Fatalf("status: %+v", c)
	}
	if got := location(t, ana.do(http.MethodGet, jira.ConnectPath, nil, nil)); got != "/?jira_error=not_configured" {
		t.Fatalf("connect foi para %q", got)
	}
	var e api.Error
	ana.decode(ana.do(http.MethodPost, "/api/v1/integrations/jira/verify", nil, ana.csrf()), http.StatusConflict, &e)
	if e.Code != "jira_not_configured" {
		t.Fatalf("verify: %+v", e)
	}
}

func TestRoutesNeedSession(t *testing.T) {
	a := newApp(t, nil)
	for _, path := range []string{"/api/v1/integrations/jira", "/api/v1/jira/issues/picker?q=PROJ-1", jira.ConnectPath, "/api/v1/integrations/jira/callback?state=x&code=y"} {
		res, err := http.Get(a.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s sem sessão = %d", path, res.StatusCode)
		}
	}
}
