package auth_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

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

const tenantID = "11111111-2222-3333-4444-555555555555"

// app é a API completa (roteador, middlewares, handlers) sobre um banco novo.
type app struct {
	t    *testing.T
	pool *pgxpool.Pool
	srv  *httptest.Server
	idp  *fakeEntra
}

// option ajusta a configuração de login do teste.
type option func(*config.Auth)

// withMicrosoft liga o login Microsoft contra um Entra ID falso.
func withMicrosoft() option { return func(c *config.Auth) { c.EntraClientID = "client-id" } }

func newApp(t *testing.T, opts ...option) *app {
	t.Helper()
	pool := testdb.New(t)
	cfg := config.Auth{
		PublicURL:               "http://horas.test",
		PasswordLogin:           true,
		SignupEnabled:           true,
		SessionIdleTimeout:      time.Hour,
		SessionMaxAge:           24 * time.Hour,
		DefaultOrganizationName: "Empresa",
	}
	for _, o := range opts {
		o(&cfg)
	}
	a := &app{t: t, pool: pool}
	if cfg.MicrosoftLogin() {
		a.idp = newFakeEntra(t, tenantID, "client-id")
		cfg.EntraAuthority = a.idp.authority()
		cfg.EntraTenantID = tenantID
		cfg.EntraClientSecret = "secret"
	}
	logger := testdb.Logger()
	a.srv = httptest.NewServer(httpserver.New(logger,
		api.NewServer(pool, db.New(pool), true),
		auth.New(cfg, pool, logger)))
	t.Cleanup(a.srv.Close)
	return a
}

// browser é um navegador com cookies que não segue redirecionamentos, para o
// teste olhar cada passo.
type browser struct {
	t      *testing.T
	app    *app
	client *http.Client
}

func (a *app) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{t: a.t, app: a, client: &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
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

func (b *browser) get(path string) *http.Response { return b.do(http.MethodGet, path, nil, nil) }

// postJSON manda um JSON como a SPA manda.
func (b *browser) postJSON(path string, body any) *http.Response {
	b.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		b.t.Fatal(err)
	}
	return b.do(http.MethodPost, path, bytes.NewReader(raw), map[string]string{"Content-Type": "application/json"})
}

// me lê GET /me; devolve o status e, com 200, a pessoa.
func (b *browser) me() (int, api.Me) {
	b.t.Helper()
	res := b.get("/api/v1/me")
	var me api.Me
	if res.StatusCode == http.StatusOK {
		if err := json.NewDecoder(res.Body).Decode(&me); err != nil {
			b.t.Fatal(err)
		}
	}
	return res.StatusCode, me
}

const senha = "senha-boa-123"

func (b *browser) signup(email, name, password string) *http.Response {
	b.t.Helper()
	return b.postJSON("/api/v1/auth/signup", map[string]string{"email": email, "name": name, "password": password})
}

func (b *browser) login(email, password string) *http.Response {
	b.t.Helper()
	return b.postJSON("/api/v1/auth/password-login", map[string]string{"email": email, "password": password})
}

// mustSignup cria a conta e devolve a pessoa logada.
func (b *browser) mustSignup(email, name string) api.Me {
	b.t.Helper()
	if res := b.signup(email, name, senha); res.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(res.Body)
		b.t.Fatalf("cadastro de %s: %d %s", email, res.StatusCode, body)
	}
	code, me := b.me()
	if code != http.StatusOK {
		b.t.Fatalf("depois do cadastro /me = %d", code)
	}
	return me
}

func errorCode(t *testing.T, res *http.Response) string {
	t.Helper()
	var e api.Error
	if err := json.NewDecoder(res.Body).Decode(&e); err != nil {
		t.Fatalf("corpo de erro inválido (status %d): %v", res.StatusCode, err)
	}
	return e.Code
}

// entraLogin faz o caminho completo: /login, "Microsoft", /callback.
// claims vão para o ID token; tamper altera o que a Microsoft devolve.
func (b *browser) entraLogin(claims map[string]any, tamper func(state, nonce *string)) *http.Response {
	b.t.Helper()
	res := b.get("/api/v1/auth/login?return_to=/semana")
	if res.StatusCode != http.StatusFound {
		b.t.Fatalf("login: status %d", res.StatusCode)
	}
	loc, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		b.t.Fatal(err)
	}
	q := loc.Query()
	if !strings.HasPrefix(loc.String(), b.app.idp.srv.URL+"/authorize") ||
		q.Get("client_id") != "client-id" || q.Get("code_challenge_method") != "S256" ||
		q.Get("redirect_uri") != "http://horas.test/api/v1/auth/callback" {
		b.t.Fatalf("redirecionamento inesperado: %s", loc)
	}
	state, nonce := q.Get("state"), q.Get("nonce")
	if tamper != nil {
		tamper(&state, &nonce)
	}
	code := uuid.NewString()
	b.app.idp.issueCode(code, q.Get("code_challenge"), nonce, claims)
	return b.get("/api/v1/auth/callback?" + url.Values{"code": {code}, "state": {state}}.Encode())
}

func location(t *testing.T, res *http.Response) string {
	t.Helper()
	if res.StatusCode != http.StatusSeeOther && res.StatusCode != http.StatusFound {
		t.Fatalf("esperava redirecionamento, veio %d", res.StatusCode)
	}
	return res.Header.Get("Location")
}

func person(oid, email, name string) map[string]any {
	return map[string]any{"oid": oid, "email": email, "name": name}
}

func TestEntraLoginCreatesUserAndSession(t *testing.T) {
	a := newApp(t, withMicrosoft())
	ana := a.browser()

	if code, _ := ana.me(); code != http.StatusUnauthorized {
		t.Fatalf("sem login, /me = %d", code)
	}
	if got := location(t, ana.entraLogin(person("oid-ana", "ana@empresa.com", "Ana"), nil)); got != "/semana" {
		t.Fatalf("depois do login foi para %q", got)
	}
	code, me := ana.me()
	if code != http.StatusOK {
		t.Fatalf("/me = %d", code)
	}
	if me.Email != "ana@empresa.com" || me.Name != "Ana" || me.Organization.Name != "Empresa" || me.CsrfToken == "" {
		t.Fatalf("me = %+v", me)
	}
	if me.Role != api.Admin {
		t.Fatalf("a primeira pessoa da organização devia ser admin, é %s", me.Role)
	}

	// Segunda pessoa: mesma organização, papel padrão.
	bia := a.browser()
	location(t, bia.entraLogin(person("oid-bia", "bia@empresa.com", "Bia"), nil))
	_, me2 := bia.me()
	if me2.Role != api.Member || me2.Organization.Id != me.Organization.Id || me2.Id == me.Id {
		t.Fatalf("segunda pessoa = %+v", me2)
	}

	// Mesmo oid com e-mail e nome novos atualiza a mesma pessoa.
	ana2 := a.browser()
	location(t, ana2.entraLogin(person("oid-ana", "ana.silva@empresa.com", "Ana Silva"), nil))
	_, me3 := ana2.me()
	if me3.Id != me.Id || me3.Email != "ana.silva@empresa.com" || me3.Name != "Ana Silva" {
		t.Fatalf("relogin = %+v", me3)
	}
}

func TestEntraUsesPreferredUsernameAndAppRoles(t *testing.T) {
	a := newApp(t, withMicrosoft())
	location(t, a.browser().entraLogin(person("oid-1", "primeira@empresa.com", "Primeira"), nil))

	b := a.browser()
	location(t, b.entraLogin(map[string]any{
		"oid": "oid-2", "preferred_username": "gestor@empresa.com", "name": "Gestor",
		"roles": []string{"Manager"},
	}, nil))
	_, me := b.me()
	if me.Email != "gestor@empresa.com" || me.Role != api.Manager {
		t.Fatalf("me = %+v", me)
	}
}

func TestEntraLinksPreRegisteredUserByEmail(t *testing.T) {
	a := newApp(t, withMicrosoft())
	ctx := context.Background()
	q := db.New(a.pool)
	// Uma admin já entrou; outra pessoa foi cadastrada por ela, sem conta ligada.
	location(t, a.browser().entraLogin(person("oid-admin", "admin@empresa.com", "Admin"), nil))
	org, err := q.GetOrganizationByEntraTenant(ctx, ptr(tenantID))
	if err != nil {
		t.Fatal(err)
	}
	pre, err := q.CreateUser(ctx, db.CreateUserParams{
		OrganizationID: org.ID, Email: "Caio@Empresa.com", Name: "Caio", Timezone: "America/Sao_Paulo", Role: "manager",
	})
	if err != nil {
		t.Fatal(err)
	}

	b := a.browser()
	location(t, b.entraLogin(person("oid-caio", "caio@empresa.com", "Caio Souza"), nil))
	_, me := b.me()
	if me.Id != pre.ID || me.Role != api.Manager {
		t.Fatalf("devia ligar ao cadastro existente %s: %+v", pre.ID, me)
	}
}

func TestEntraRejectsBadCallbacks(t *testing.T) {
	a := newApp(t, withMicrosoft())
	cases := []struct {
		name   string
		claims map[string]any
		tamper func(state, nonce *string)
		want   string
	}{
		{"state de outro navegador", nil, func(s, _ *string) { *s = "outro" }, "state"},
		{"nonce trocado", nil, func(_, n *string) { *n = "outro" }, "token"},
		{"outro tenant", map[string]any{"tid": "99999999-0000-0000-0000-000000000000"}, nil, "tenant"},
		{"audiência errada", map[string]any{"aud": "outro-app"}, nil, "token"},
		{"token vencido", map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}, nil, "token"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := a.browser()
			claims := person("oid-x", "x@empresa.com", "X")
			for k, v := range c.claims {
				claims[k] = v
			}
			got := location(t, b.entraLogin(claims, c.tamper))
			if got != "/?login_error="+c.want {
				t.Fatalf("foi para %q, esperava login_error=%s", got, c.want)
			}
			if code, _ := b.me(); code != http.StatusUnauthorized {
				t.Fatalf("login recusado deixou sessão: /me = %d", code)
			}
		})
	}

	t.Run("state usado duas vezes", func(t *testing.T) {
		b := a.browser()
		res := b.get("/api/v1/auth/login")
		loc, _ := url.Parse(res.Header.Get("Location"))
		q := loc.Query()
		for i, want := range []string{"/", "/?login_error=expired"} {
			code := uuid.NewString()
			a.idp.issueCode(code, q.Get("code_challenge"), q.Get("nonce"), person("oid-y", "y@empresa.com", "Y"))
			// O callback apaga o cookie de login; o atacante teria o state, não o cookie.
			b.client.Jar.SetCookies(mustURL(a.srv.URL+"/api/v1/auth/"), []*http.Cookie{{Name: "timetrack_login", Value: q.Get("state"), Path: "/api/v1/auth/"}})
			got := location(t, b.get("/api/v1/auth/callback?"+url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()))
			if got != want {
				t.Fatalf("tentativa %d foi para %q, esperava %q", i+1, got, want)
			}
		}
	})
}

func TestSignupAndPasswordLogin(t *testing.T) {
	a := newApp(t)
	ana := a.browser()
	if code, _ := ana.me(); code != http.StatusUnauthorized {
		t.Fatalf("sem login, /me = %d", code)
	}

	me := ana.mustSignup("  Ana@Empresa.com ", "Ana")
	if me.Email != "ana@empresa.com" || me.Name != "Ana" || me.Role != api.Admin || me.Organization.Name != "Empresa" {
		t.Fatalf("a primeira conta devia ser admin da organização padrão: %+v", me)
	}

	bia := a.browser()
	me2 := bia.mustSignup("bia@empresa.com", "Bia")
	if me2.Role != api.Member || me2.Organization.Id != me.Organization.Id {
		t.Fatalf("segunda conta = %+v", me2)
	}

	// Sai e entra de novo com a senha (o e-mail não diferencia maiúsculas).
	if res := ana.do(http.MethodPost, "/api/v1/auth/logout", nil, map[string]string{auth.CSRFHeader: me.CsrfToken}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("logout = %d", res.StatusCode)
	}
	if res := ana.login("ana@empresa.com", "senha-errada"); res.StatusCode != http.StatusUnauthorized || errorCode(t, res) != "invalid_credentials" {
		t.Fatalf("senha errada = %d", res.StatusCode)
	}
	if code, _ := ana.me(); code != http.StatusUnauthorized {
		t.Fatalf("senha errada deixou sessão: %d", code)
	}
	if res := ana.login("ANA@empresa.com", senha); res.StatusCode != http.StatusNoContent {
		t.Fatalf("login = %d", res.StatusCode)
	}
	if code, again := ana.me(); code != http.StatusOK || again.Id != me.Id {
		t.Fatalf("depois do login: %d %+v", code, again)
	}

	// Entrar com outra conta no mesmo navegador encerra a sessão anterior.
	old := sessionCookie(t, ana)
	if res := ana.login("bia@empresa.com", senha); res.StatusCode != http.StatusNoContent {
		t.Fatalf("login da Bia = %d", res.StatusCode)
	}
	c := a.browser()
	c.client.Jar.SetCookies(mustURL(a.srv.URL), []*http.Cookie{{Name: "timetrack_session", Value: old}})
	if code, _ := c.me(); code != http.StatusUnauthorized {
		t.Fatalf("a sessão anterior devia acabar: %d", code)
	}

	var hash string
	if err := a.pool.QueryRow(context.Background(), "SELECT password_hash FROM users WHERE id = $1", me.Id).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$") || strings.Contains(hash, senha) {
		t.Fatalf("senha guardada de forma errada: %s", hash)
	}
}

func TestSignupValidation(t *testing.T) {
	a := newApp(t)
	a.browser().mustSignup("ana@empresa.com", "Ana")

	cases := []struct {
		name               string
		email, nome, senha string
		status             int
		code               string
	}{
		{"e-mail inválido", "ana", "Ana", senha, http.StatusBadRequest, "invalid_email"},
		{"e-mail com nome", "Ana <x@empresa.com>", "Ana", senha, http.StatusBadRequest, "invalid_email"},
		{"sem nome", "x@empresa.com", "  ", senha, http.StatusBadRequest, "name_required"},
		{"senha curta", "x@empresa.com", "X", "1234567", http.StatusBadRequest, "weak_password"},
		{"senha igual ao e-mail", "x@empresa.com", "X", "x@empresa.com", http.StatusBadRequest, "weak_password"},
		{"e-mail repetido", "ANA@empresa.com", "Outra Ana", senha, http.StatusConflict, "email_taken"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := a.browser()
			res := b.signup(c.email, c.nome, c.senha)
			if res.StatusCode != c.status || errorCode(t, res) != c.code {
				t.Fatalf("status %d, esperava %d %s", res.StatusCode, c.status, c.code)
			}
			if code, _ := b.me(); code != http.StatusUnauthorized {
				t.Fatalf("cadastro recusado deixou sessão: %d", code)
			}
		})
	}

	t.Run("formulário de outro site", func(t *testing.T) {
		form := url.Values{"email": {"x@empresa.com"}, "name": {"X"}, "password": {senha}}
		res := a.browser().do(http.MethodPost, "/api/v1/auth/signup", strings.NewReader(form.Encode()),
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
		if res.StatusCode != http.StatusUnsupportedMediaType {
			t.Fatalf("formulário = %d", res.StatusCode)
		}
		res = a.browser().do(http.MethodPost, "/api/v1/auth/password-login", strings.NewReader(`{"email":"ana@empresa.com","password":"`+senha+`"}`),
			map[string]string{"Content-Type": "application/json", "Sec-Fetch-Site": "cross-site"})
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("login vindo de outro site = %d", res.StatusCode)
		}
	})
}

// Um cadastro feito por um admin (ou pela Microsoft) não pode ser tomado por
// quem cria uma conta com o mesmo e-mail.
func TestSignupDoesNotTakeOverExistingUser(t *testing.T) {
	a := newApp(t)
	me := a.browser().mustSignup("admin@empresa.com", "Admin")
	if _, err := db.New(a.pool).CreateUser(context.Background(), db.CreateUserParams{
		OrganizationID: me.Organization.Id, Email: "gestor@empresa.com", Name: "Gestor", Timezone: "UTC", Role: "manager",
	}); err != nil {
		t.Fatal(err)
	}
	b := a.browser()
	if res := b.signup("gestor@empresa.com", "Intruso", senha); res.StatusCode != http.StatusConflict {
		t.Fatalf("cadastro por cima de pessoa existente = %d", res.StatusCode)
	}
	// Sem senha cadastrada, o login por senha também não entra.
	if res := b.login("gestor@empresa.com", senha); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("login de pessoa sem senha = %d", res.StatusCode)
	}
}

func TestSignupRestrictions(t *testing.T) {
	t.Run("domínios", func(t *testing.T) {
		a := newApp(t, func(c *config.Auth) { c.SignupAllowedDomains = []string{"empresa.com"} })
		res := a.browser().signup("x@gmail.com", "X", senha)
		if res.StatusCode != http.StatusForbidden || errorCode(t, res) != "domain_not_allowed" {
			t.Fatalf("domínio de fora = %d", res.StatusCode)
		}
		a.browser().mustSignup("x@empresa.com", "X")
	})
	t.Run("cadastro desligado", func(t *testing.T) {
		a := newApp(t, func(c *config.Auth) { c.SignupEnabled = false })
		if res := a.browser().signup("x@empresa.com", "X", senha); res.StatusCode != http.StatusNotFound {
			t.Fatalf("cadastro desligado = %d", res.StatusCode)
		}
	})
	t.Run("login por senha desligado", func(t *testing.T) {
		a := newApp(t, withMicrosoft(), func(c *config.Auth) { c.PasswordLogin, c.SignupEnabled = false, false })
		if res := a.browser().login("x@empresa.com", senha); res.StatusCode != http.StatusNotFound {
			t.Fatalf("login por senha desligado = %d", res.StatusCode)
		}
	})
}

func TestMethods(t *testing.T) {
	var m auth.Methods
	res := newApp(t, func(c *config.Auth) { c.SignupAllowedDomains = []string{"empresa.com"} }).browser().get("/api/v1/auth/methods")
	if err := json.NewDecoder(res.Body).Decode(&m); err != nil {
		t.Fatal(err)
	}
	if m.Microsoft || !m.Password || !m.Signup || len(m.SignupDomains) != 1 {
		t.Fatalf("methods = %+v", m)
	}
	// Sem Microsoft, a rota que leva à Microsoft não existe.
	if res := newApp(t).browser().get("/api/v1/auth/login"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("/auth/login sem Microsoft = %d", res.StatusCode)
	}

	res = newApp(t, withMicrosoft()).browser().get("/api/v1/auth/methods")
	if err := json.NewDecoder(res.Body).Decode(&m); err != nil {
		t.Fatal(err)
	}
	if !m.Microsoft || m.SignupDomains == nil {
		t.Fatalf("methods = %+v", m)
	}
}

// A resposta para e-mail sem conta é a mesma de senha errada.
func TestPasswordLoginDoesNotRevealAccounts(t *testing.T) {
	a := newApp(t)
	a.browser().mustSignup("ana@empresa.com", "Ana")
	unknown := a.browser().login("ninguem@empresa.com", senha)
	wrong := a.browser().login("ana@empresa.com", "outra-senha")
	b1, _ := io.ReadAll(unknown.Body)
	b2, _ := io.ReadAll(wrong.Body)
	if unknown.StatusCode != http.StatusUnauthorized || unknown.StatusCode != wrong.StatusCode || string(b1) != string(b2) {
		t.Fatalf("respostas diferentes: %d %s / %d %s", unknown.StatusCode, b1, wrong.StatusCode, b2)
	}
}

func TestPasswordLoginLockout(t *testing.T) {
	a := newApp(t)
	me := a.browser().mustSignup("ana@empresa.com", "Ana")
	b := a.browser()
	for i := 0; i < 5; i++ {
		if res := b.login("ana@empresa.com", "errada"); res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("tentativa %d = %d", i+1, res.StatusCode)
		}
	}
	// Travada: nem a senha certa entra.
	if res := b.login("ana@empresa.com", senha); res.StatusCode != http.StatusTooManyRequests || errorCode(t, res) != "too_many_attempts" {
		t.Fatalf("depois de 5 erros = %d", res.StatusCode)
	}
	// Passado o bloqueio, a senha certa entra e zera o contador.
	if _, err := a.pool.Exec(context.Background(), "UPDATE users SET locked_until = now() - interval '1 second' WHERE id = $1", me.Id); err != nil {
		t.Fatal(err)
	}
	if res := b.login("ana@empresa.com", senha); res.StatusCode != http.StatusNoContent {
		t.Fatalf("depois do bloqueio = %d", res.StatusCode)
	}
	var failed int
	if err := a.pool.QueryRow(context.Background(), "SELECT failed_logins FROM users WHERE id = $1", me.Id).Scan(&failed); err != nil {
		t.Fatal(err)
	}
	if failed != 0 {
		t.Fatalf("contador = %d", failed)
	}
}

// Quem se cadastrou com senha e depois entra pela Microsoft com o mesmo e-mail
// continua sendo a mesma pessoa, na mesma organização.
func TestMicrosoftLoginJoinsPasswordOrganization(t *testing.T) {
	a := newApp(t, withMicrosoft())
	me := a.browser().mustSignup("ana@empresa.com", "Ana")

	b := a.browser()
	location(t, b.entraLogin(person("oid-ana", "ana@empresa.com", "Ana Souza"), nil))
	_, viaMs := b.me()
	if viaMs.Id != me.Id || viaMs.Organization.Id != me.Organization.Id {
		t.Fatalf("Microsoft criou outra pessoa: senha=%+v microsoft=%+v", me, viaMs)
	}
	c := a.browser()
	location(t, c.entraLogin(person("oid-bia", "bia@empresa.com", "Bia"), nil))
	if _, bia := c.me(); bia.Organization.Id != me.Organization.Id || bia.Role != api.Member {
		t.Fatalf("nova pessoa pela Microsoft = %+v", bia)
	}
	// A senha continua valendo.
	if res := a.browser().login("ana@empresa.com", senha); res.StatusCode != http.StatusNoContent {
		t.Fatalf("login por senha depois da Microsoft = %d", res.StatusCode)
	}
}

// O critério do M04: uma pessoa logada só enxerga os próprios dados, e
// nenhum cookie que não seja o da própria sessão dá acesso.
func TestPeopleOnlySeeTheirOwnData(t *testing.T) {
	a := newApp(t)
	ana, bia := a.browser(), a.browser()
	meAna := ana.mustSignup("ana@empresa.com", "Ana")
	meBia := bia.mustSignup("bia@empresa.com", "Bia")

	if _, again := ana.me(); again.Id != meAna.Id {
		t.Fatalf("a Ana devia ver só a si: %+v", again)
	}
	if _, again := bia.me(); again.Id != meBia.Id {
		t.Fatalf("a Bia devia ver só a si: %+v", again)
	}
	if meAna.Id == meBia.Id || meAna.CsrfToken == meBia.CsrfToken {
		t.Fatal("duas pessoas com a mesma identidade ou o mesmo token anti-CSRF")
	}

	// Cookie inventado, cookie de outra sessão alterado e vazio não entram.
	for _, value := range []string{"inventado", sessionCookie(t, ana) + "x", ""} {
		intruso := a.browser()
		intruso.client.Jar.SetCookies(mustURL(a.srv.URL), []*http.Cookie{{Name: "timetrack_session", Value: value}})
		if code, _ := intruso.me(); code != http.StatusUnauthorized {
			t.Fatalf("cookie %q: /me = %d", value, code)
		}
	}
	if _, err := a.pool.Exec(context.Background(),
		"UPDATE sessions SET expires_at = now() - interval '1 second' WHERE user_id = $1", meBia.Id); err != nil {
		t.Fatal(err)
	}
	if code, _ := bia.me(); code != http.StatusUnauthorized {
		t.Fatalf("sessão vencida: /me = %d", code)
	}
	if code, me := ana.me(); code != http.StatusOK || me.Id != meAna.Id {
		t.Fatalf("a sessão da Ana não devia mudar: %d %+v", code, me)
	}
}

func TestCSRFAndLogout(t *testing.T) {
	a := newApp(t)
	b := a.browser()
	me := b.mustSignup("ana@empresa.com", "Ana")

	// Mutação sem o cabeçalho, ou com o token errado, é barrada antes do handler.
	if res := b.do(http.MethodPost, "/api/v1/me", nil, nil); res.StatusCode != http.StatusForbidden {
		t.Fatalf("POST sem token = %d", res.StatusCode)
	}
	if res := b.do(http.MethodPost, "/api/v1/me", nil, map[string]string{auth.CSRFHeader: "errado"}); res.StatusCode != http.StatusForbidden {
		t.Fatalf("POST com token errado = %d", res.StatusCode)
	}
	// Com o token certo passa pelo middleware (e o roteador diz que POST /me não existe).
	if res := b.do(http.MethodPost, "/api/v1/me", nil, map[string]string{auth.CSRFHeader: me.CsrfToken}); res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST com token certo = %d", res.StatusCode)
	}
	// Sem sessão, a mutação é 401 (e não 403).
	if res := a.browser().do(http.MethodPost, "/api/v1/me", nil, nil); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("POST sem sessão = %d", res.StatusCode)
	}

	old := sessionCookie(t, b)
	if res := b.do(http.MethodPost, "/api/v1/auth/logout", nil, nil); res.StatusCode != http.StatusForbidden {
		t.Fatalf("logout sem token = %d", res.StatusCode)
	}
	if res := b.do(http.MethodPost, "/api/v1/auth/logout", nil, map[string]string{auth.CSRFHeader: me.CsrfToken}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("logout = %d", res.StatusCode)
	}
	if code, _ := b.me(); code != http.StatusUnauthorized {
		t.Fatalf("depois do logout /me = %d", code)
	}
	// O cookie antigo, guardado por alguém, também não vale mais.
	c := a.browser()
	c.client.Jar.SetCookies(mustURL(a.srv.URL), []*http.Cookie{{Name: "timetrack_session", Value: old}})
	if code, _ := c.me(); code != http.StatusUnauthorized {
		t.Fatalf("cookie depois do logout: /me = %d", code)
	}
}

func TestInactiveUserLosesAccess(t *testing.T) {
	a := newApp(t)
	b := a.browser()
	me := b.mustSignup("ana@empresa.com", "Ana")
	if _, err := a.pool.Exec(context.Background(), "UPDATE users SET active = false WHERE id = $1", me.Id); err != nil {
		t.Fatal(err)
	}
	if code, _ := b.me(); code != http.StatusUnauthorized {
		t.Fatalf("pessoa desativada: /me = %d", code)
	}
	// Só quem sabe a senha descobre que a conta está desativada.
	if res := a.browser().login("ana@empresa.com", "errada"); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("senha errada de pessoa desativada = %d", res.StatusCode)
	}
	if res := a.browser().login("ana@empresa.com", senha); res.StatusCode != http.StatusForbidden || errorCode(t, res) != "inactive" {
		t.Fatalf("login de pessoa desativada = %d", res.StatusCode)
	}
}

func TestPublicRoutesWorkWithoutSession(t *testing.T) {
	a := newApp(t)
	b := a.browser()
	for _, path := range []string{"/api/v1/health", "/api/v1/version", "/api/v1/openapi.json", "/api/v1/auth/methods", "/healthz"} {
		if res := b.get(path); res.StatusCode >= 300 {
			t.Errorf("%s = %d", path, res.StatusCode)
		}
	}
}

func sessionCookie(t *testing.T, b *browser) string {
	t.Helper()
	for _, c := range b.client.Jar.Cookies(mustURL(b.app.srv.URL)) {
		if c.Name == "timetrack_session" {
			return c.Value
		}
	}
	t.Fatal("sem cookie de sessão")
	return ""
}

func mustURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

func ptr[T any](v T) *T { return &v }
