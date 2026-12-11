package outlook_test

import (
	"context"
	"encoding/json"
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
	"github.com/alveshm/timetrack/backend/internal/outlook"
	"github.com/alveshm/timetrack/backend/internal/testdb"
)

func TestMain(m *testing.M) { testdb.Main(m) }

// app é a API completa (login por senha, rotas do Outlook e o webhook) com a
// Microsoft falsa no lugar do identity platform e do Graph.
type app struct {
	t     *testing.T
	pool  *pgxpool.Pool
	srv   *httptest.Server
	fake  *fakeMicrosoft
	svc   *outlook.Service
	cfg   config.Outlook
	clock *clock
}

// clock anda com o relógio real, mais o quanto o teste adiantou.
type clock struct {
	mu     sync.Mutex
	offset time.Duration
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.offset)
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.offset += d
	c.mu.Unlock()
}

func newApp(t *testing.T, tweak func(*config.Outlook)) *app {
	t.Helper()
	a := &app{t: t, pool: testdb.New(t), fake: newFakeMicrosoft(t), clock: &clock{}}
	a.cfg = config.Outlook{
		Enabled:      true,
		ClientID:     "outlook-app",
		ClientSecret: "outlook-secret",
		TenantID:     "tenant-1",
		Authority:    a.fake.srv.URL,
		GraphURL:     a.fake.graphURL(),
		CallbackURL:  "http://horas.test/api/v1/integrations/outlook/callback",
		WebhookURL:   "https://horas.test/api/v1/webhooks/msgraph",
		SyncInterval: 5 * time.Minute,
		PastDays:     14,
		FutureDays:   28,
		TokenKeys:    [][]byte{[]byte("0123456789abcdef0123456789abcdef")},
	}
	if tweak != nil {
		tweak(&a.cfg)
	}
	logger := testdb.Logger()
	svc, err := outlook.NewService(a.cfg, a.pool, logger)
	if err != nil {
		t.Fatal(err)
	}
	svc.SetClockForTest(a.clock.Now)
	a.svc = svc
	authCfg := config.Auth{
		PasswordLogin:           true,
		SignupEnabled:           true,
		PublicURL:               "http://horas.test",
		SessionIdleTimeout:      time.Hour,
		SessionMaxAge:           24 * time.Hour,
		DefaultOrganizationName: "Empresa",
	}
	a.srv = httptest.NewServer(httpserver.New(logger,
		api.NewServer(a.pool, db.New(a.pool), true, api.WithOutlook(svc)),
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

func (a *app) login(email string) *browser {
	a.t.Helper()
	jar, _ := cookiejar.New(nil)
	b := &browser{t: a.t, app: a, client: &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	body := `{"email":"` + email + `","name":"` + email + `","password":"senha-de-teste"}`
	res := b.do(http.MethodPost, "/api/v1/auth/signup", strings.NewReader(body), map[string]string{"Content-Type": "application/json"})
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
	if b.me.CsrfToken != "" {
		req.Header.Set(auth.CSRFHeader, b.me.CsrfToken)
	}
	res, err := b.client.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { res.Body.Close() })
	return res
}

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

func (b *browser) status() api.OutlookConnection {
	b.t.Helper()
	var c api.OutlookConnection
	b.decode(b.do(http.MethodGet, "/api/v1/integrations/outlook", nil, nil), http.StatusOK, &c)
	return c
}

func (b *browser) suggestions() []api.CalendarSuggestion {
	b.t.Helper()
	now := b.app.clock.Now()
	q := url.Values{
		"from": {now.AddDate(0, 0, -20).UTC().Format(time.RFC3339)},
		"to":   {now.AddDate(0, 0, 30).UTC().Format(time.RFC3339)},
	}
	var list api.CalendarSuggestionList
	b.decode(b.do(http.MethodGet, "/api/v1/calendar-suggestions?"+q.Encode(), nil, nil), http.StatusOK, &list)
	return list.Items
}

// connect passa pelo consentimento da Microsoft com a conta dada e devolve
// para onde o callback mandou o navegador.
func (b *browser) connect(account, name, mail string) string {
	b.t.Helper()
	res := b.do(http.MethodGet, outlook.ConnectPath+"?return_to=/integracoes", nil, nil)
	if res.StatusCode != http.StatusSeeOther {
		b.t.Fatalf("connect: %d", res.StatusCode)
	}
	authz, _ := url.Parse(res.Header.Get("Location"))
	q := authz.Query()
	if authz.Path != "/tenant-1/oauth2/v2.0/authorize" || q.Get("client_id") != "outlook-app" ||
		!strings.Contains(q.Get("scope"), "Calendars.Read") || !strings.Contains(q.Get("scope"), "offline_access") ||
		q.Get("redirect_uri") != b.app.cfg.CallbackURL || q.Get("state") == "" {
		b.t.Fatalf("pedido de consentimento: %s", authz)
	}
	code := b.app.fake.addAccount(account, name, mail)
	res = b.do(http.MethodGet, "/api/v1/integrations/outlook/callback?"+url.Values{"code": {code}, "state": {q.Get("state")}}.Encode(), nil, nil)
	if res.StatusCode != http.StatusSeeOther {
		b.t.Fatalf("callback: %d", res.StatusCode)
	}
	return res.Header.Get("Location")
}

func (a *app) sync(userID uuid.UUID) outlook.SyncResult {
	a.t.Helper()
	res, err := a.svc.SyncUser(context.Background(), userID)
	if err != nil {
		a.t.Fatalf("sync: %v", err)
	}
	return res
}

func subjects(items []api.CalendarSuggestion) []string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = s.Subject
	}
	return out
}

func TestConnectFlow(t *testing.T) {
	a := newApp(t, nil)
	ana := a.login("ana@empresa.com")

	if st := ana.status(); st.Status != api.OutlookNotConnected || st.ConnectUrl != outlook.ConnectPath {
		t.Fatalf("antes de conectar: %+v", st)
	}
	if got := ana.connect("ms-ana", "Ana Silva", "ana@empresa.com"); got != "/integracoes?outlook=connected" {
		t.Fatalf("volta: %s", got)
	}
	st := ana.status()
	if st.Status != api.OutlookConnected || st.Account == nil || st.Account.Email != "ana@empresa.com" || st.Account.DisplayName != "Ana Silva" {
		t.Fatalf("depois de conectar: %+v", st)
	}
	if st.LastSyncedAt != nil || st.Notifications {
		t.Fatalf("ainda não leu a agenda: %+v", st)
	}
	// A conexão já pede a primeira leitura ao worker.
	ids, err := db.New(a.pool).ListOutlookCalendarsToSync(context.Background(), db.ListOutlookCalendarsToSyncParams{StaleBefore: time.Now().Add(-time.Hour), MaxRows: 10})
	if err != nil || len(ids) != 1 || ids[0] != ana.me.Id {
		t.Fatalf("leitura pedida: %v %v", ids, err)
	}

	// Recusar o consentimento volta com o código de erro; state reaproveitado também.
	res := ana.do(http.MethodGet, outlook.ConnectPath, nil, nil)
	state := mustURL(t, res.Header.Get("Location")).Query().Get("state")
	res = ana.do(http.MethodGet, "/api/v1/integrations/outlook/callback?"+url.Values{"error": {"access_denied"}, "state": {state}}.Encode(), nil, nil)
	if got := res.Header.Get("Location"); got != "/?outlook_error=denied" {
		t.Fatalf("recusa: %s", got)
	}
	res = ana.do(http.MethodGet, "/api/v1/integrations/outlook/callback?"+url.Values{"code": {"x"}, "state": {state}}.Encode(), nil, nil)
	if got := res.Header.Get("Location"); got != "/?outlook_error=state" {
		t.Fatalf("state reaproveitado: %s", got)
	}

	// O state de uma pessoa não serve para outra.
	bia := a.login("bia@empresa.com")
	res = ana.do(http.MethodGet, outlook.ConnectPath, nil, nil)
	state = mustURL(t, res.Header.Get("Location")).Query().Get("state")
	code := a.fake.addAccount("ms-bia", "Bia", "bia@empresa.com")
	res = bia.do(http.MethodGet, "/api/v1/integrations/outlook/callback?"+url.Values{"code": {code}, "state": {state}}.Encode(), nil, nil)
	if got := res.Header.Get("Location"); got != "/?outlook_error=state" {
		t.Fatalf("state de outra pessoa: %s", got)
	}
	if st := bia.status(); st.Status != api.OutlookNotConnected {
		t.Fatalf("bia não conectou: %+v", st)
	}

	// Sem sessão, connect e callback não passam.
	anon := &browser{t: t, app: a, client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if res := anon.do(http.MethodGet, outlook.ConnectPath, nil, nil); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("connect sem sessão: %d", res.StatusCode)
	}
}

func TestNotConfigured(t *testing.T) {
	a := newApp(t, func(c *config.Outlook) { c.Enabled = false })
	ana := a.login("ana@empresa.com")
	if st := ana.status(); st.Status != api.OutlookNotConfigured {
		t.Fatalf("status: %+v", st)
	}
	res := ana.do(http.MethodGet, outlook.ConnectPath, nil, nil)
	if got := res.Header.Get("Location"); got != "/?outlook_error=not_configured" {
		t.Fatalf("connect: %s", got)
	}
	var e api.Error
	ana.decode(ana.do(http.MethodPost, "/api/v1/integrations/outlook/sync", nil, nil), http.StatusConflict, &e)
	if e.Code != "outlook_not_configured" {
		t.Fatalf("sync: %+v", e)
	}
	if res := ana.do(http.MethodPost, outlook.WebhookPath+"?validationToken=abc", nil, nil); res.StatusCode != http.StatusNotFound {
		t.Fatalf("webhook desligado: %d", res.StatusCode)
	}
}

func TestSyncTurnsMeetingsIntoSuggestions(t *testing.T) {
	a := newApp(t, nil)
	ana := a.login("ana@empresa.com")
	ana.connect("ms-ana", "Ana", "ana@empresa.com")
	base := time.Now().UTC().Truncate(time.Hour).Add(-48 * time.Hour)

	f := a.fake
	f.put("ms-ana", event("a", "Daily", base, 30*time.Minute, nil))
	f.put("ms-ana", event("b", "Planejamento", base.Add(2*time.Hour), time.Hour, nil))
	f.put("ms-ana", event("c", "Feriado", base, 24*time.Hour, map[string]any{"isAllDay": true}))
	f.put("ms-ana", event("d", "Cancelada", base.Add(3*time.Hour), time.Hour, map[string]any{"isCancelled": true}))
	f.put("ms-ana", event("e", "Recusada", base.Add(4*time.Hour), time.Hour, map[string]any{"responseStatus": map[string]string{"response": "declined"}}))
	f.put("ms-ana", event("f", "Lembrete", base.Add(5*time.Hour), 15*time.Minute, map[string]any{"showAs": "free"}))
	f.put("ms-ana", event("g", "Retro", base.Add(6*time.Hour), time.Hour, nil))
	f.throttle = 1 // a primeira página responde 429 e o cliente tenta de novo

	res := a.sync(ana.me.Id)
	if !res.Full || res.Upserts != 3 {
		t.Fatalf("primeira leitura: %+v", res)
	}
	got := ana.suggestions()
	if strings.Join(subjects(got), ",") != "Daily,Planejamento,Retro" {
		t.Fatalf("sugestões: %v", subjects(got))
	}
	daily := got[0]
	if !daily.StartsAt.Equal(base) || !daily.EndsAt.Equal(base.Add(30*time.Minute)) || daily.Location != "Sala 1" ||
		daily.Organizer != "Carla" || daily.WebLink == nil || daily.Status != api.SuggestionOpen {
		t.Fatalf("daily: %+v", daily)
	}
	for _, p := range f.prefer {
		if !strings.Contains(p, `outlook.timezone="UTC"`) {
			t.Fatalf("Prefer sem UTC: %q", p)
		}
	}
	st := ana.status()
	if st.LastSyncedAt == nil || !st.Notifications || st.LastError != nil {
		t.Fatalf("status depois da leitura: %+v", st)
	}
	sub := f.subscription("ms-ana")
	if sub == nil || sub.Resource != "me/events" || sub.ChangeType != "created,updated,deleted" ||
		sub.NotificationURL != a.cfg.WebhookURL || len(sub.ClientState) < 32 {
		t.Fatalf("assinatura: %+v", sub)
	}

	// Mudanças: a daily muda de horário, a retro é cancelada, o planejamento
	// é apagado e uma reunião nova aparece.
	f.put("ms-ana", event("a", "Daily", base.Add(15*time.Minute), 30*time.Minute, nil))
	f.put("ms-ana", event("g", "Retro", base.Add(6*time.Hour), time.Hour, map[string]any{"isCancelled": true}))
	f.remove("ms-ana", "b")
	f.put("ms-ana", event("h", "Cliente X", base.Add(24*time.Hour), 90*time.Minute, nil))
	res = a.sync(ana.me.Id)
	if res.Full {
		t.Fatalf("segunda leitura devia seguir o delta: %+v", res)
	}
	got = ana.suggestions()
	if strings.Join(subjects(got), ",") != "Daily,Cliente X" || !got[0].StartsAt.Equal(base.Add(15*time.Minute)) {
		t.Fatalf("depois das mudanças: %+v", got)
	}

	// O Graph esquece o delta: a leitura recomeça completa e confere tudo.
	f.forgetDeltas("ms-ana")
	f.put("ms-ana", event("i", "1:1", base.Add(26*time.Hour), 30*time.Minute, nil))
	res = a.sync(ana.me.Id)
	if !res.Full {
		t.Fatalf("delta esquecido devia virar leitura completa: %+v", res)
	}
	if strings.Join(subjects(ana.suggestions()), ",") != "Daily,Cliente X,1:1" {
		t.Fatalf("depois da leitura completa: %v", subjects(ana.suggestions()))
	}

	// Outra pessoa não vê as sugestões da Ana.
	bia := a.login("bia@empresa.com")
	if got := bia.suggestions(); len(got) != 0 {
		t.Fatalf("bia vê sugestões da ana: %v", subjects(got))
	}
}

func TestSuggestionStatusSurvivesChanges(t *testing.T) {
	a := newApp(t, nil)
	ana := a.login("ana@empresa.com")
	ana.connect("ms-ana", "Ana", "ana@empresa.com")
	base := time.Now().UTC().Truncate(time.Hour).Add(-24 * time.Hour)
	a.fake.put("ms-ana", event("a", "Daily", base, 30*time.Minute, nil))
	a.fake.put("ms-ana", event("b", "Review", base.Add(time.Hour), time.Hour, nil))
	a.sync(ana.me.Id)
	got := ana.suggestions()

	var s api.CalendarSuggestion
	ana.decode(ana.do(http.MethodPost, "/api/v1/calendar-suggestions/"+got[0].Id.String()+"/dismiss", nil, nil), http.StatusOK, &s)
	if s.Status != api.SuggestionDismissed {
		t.Fatalf("dismiss: %+v", s)
	}
	// A reunião ignorada muda de horário no Outlook: continua ignorada.
	a.fake.put("ms-ana", event("a", "Daily", base.Add(5*time.Minute), 30*time.Minute, nil))
	a.sync(ana.me.Id)
	if got := ana.suggestions(); len(got) != 1 || got[0].Subject != "Review" {
		t.Fatalf("ignorada voltou: %v", subjects(got))
	}
}

func TestWebhook(t *testing.T) {
	a := newApp(t, nil)
	ana := a.login("ana@empresa.com")
	ana.connect("ms-ana", "Ana", "ana@empresa.com")
	a.sync(ana.me.Id)
	sub := a.fake.subscription("ms-ana")
	if sub == nil {
		t.Fatal("sem assinatura")
	}
	q := db.New(a.pool)
	ctx := context.Background()

	// Validação: o Graph manda o token e espera o mesmo texto de volta, sem sessão.
	res, err := http.Post(a.srv.URL+outlook.WebhookPath+"?validationToken="+url.QueryEscape("Validation: abc 123"), "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || string(body) != "Validation: abc 123" || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain") {
		t.Fatalf("validação: %d %q %s", res.StatusCode, body, res.Header.Get("Content-Type"))
	}

	pending := func() bool {
		t.Helper()
		ids, err := q.ListOutlookCalendarsToSync(ctx, db.ListOutlookCalendarsToSyncParams{StaleBefore: time.Now().Add(-time.Hour), MaxRows: 10})
		if err != nil {
			t.Fatal(err)
		}
		return len(ids) == 1
	}
	notify := func(subID, state, lifecycle string) int {
		t.Helper()
		n := map[string]any{"subscriptionId": subID, "clientState": state, "changeType": "created", "resource": "Users/x/Events/y"}
		if lifecycle != "" {
			n["lifecycleEvent"] = lifecycle
		}
		raw, _ := json.Marshal(map[string]any{"value": []any{n}})
		res, err := http.Post(a.srv.URL+outlook.WebhookPath, "application/json", strings.NewReader(string(raw)))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if pending() {
		t.Fatal("logo depois de ler não devia ter leitura pendente")
	}
	time.Sleep(10 * time.Millisecond) // o pedido precisa ser depois da última leitura
	if s := notify(sub.ID, "segredo-errado", ""); s != http.StatusAccepted || pending() {
		t.Fatalf("clientState errado não pode pedir leitura (status %d)", s)
	}
	if s := notify("sub-desconhecida", sub.ClientState, ""); s != http.StatusAccepted || pending() {
		t.Fatalf("assinatura desconhecida (status %d)", s)
	}
	if s := notify(sub.ID, sub.ClientState, ""); s != http.StatusAccepted || !pending() {
		t.Fatalf("notificação válida devia pedir leitura (status %d)", s)
	}
	if res, _ := http.Post(a.srv.URL+outlook.WebhookPath, "application/json", strings.NewReader("{")); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("corpo inválido: %d", res.StatusCode)
	}

	// Reunião nova + notificação: a leitura seguinte traz a sugestão.
	a.fake.put("ms-ana", event("nova", "Reunião nova", time.Now().UTC().Truncate(time.Hour), time.Hour, nil))
	a.sync(ana.me.Id)
	if got := subjects(ana.suggestions()); len(got) != 1 || got[0] != "Reunião nova" {
		t.Fatalf("sugestões: %v", got)
	}

	// O Graph pede reautorização: a próxima leitura renova a assinatura.
	if s := notify(sub.ID, sub.ClientState, "reauthorizationRequired"); s != http.StatusAccepted {
		t.Fatalf("ciclo de vida: %d", s)
	}
	a.sync(ana.me.Id)
	if calls := strings.Join(a.fake.subCalls, ","); calls != "POST,PATCH "+sub.ID {
		t.Fatalf("chamadas de assinatura: %s", calls)
	}

	// Perto de vencer, renova; se o Graph não conhece mais, cria outra.
	a.clock.Advance(50 * time.Hour)
	a.fake.mu.Lock()
	delete(a.fake.subs, sub.ID)
	a.fake.mu.Unlock()
	a.fake.expireAccess() // e o access token venceu junto: renova com o refresh token
	a.sync(ana.me.Id)
	if calls := strings.Join(a.fake.subCalls, ","); calls != "POST,PATCH "+sub.ID+",PATCH "+sub.ID+",POST" {
		t.Fatalf("chamadas de assinatura: %s", calls)
	}
	if a.fake.subscription("ms-ana") == nil || a.fake.refreshes != 1 {
		t.Fatalf("assinatura nova e um refresh: %+v %d", a.fake.subscription("ms-ana"), a.fake.refreshes)
	}
}

func TestNeedsReauthAndDisconnect(t *testing.T) {
	a := newApp(t, nil)
	ana := a.login("ana@empresa.com")
	ana.connect("ms-ana", "Ana", "ana@empresa.com")
	a.fake.put("ms-ana", event("a", "Daily", time.Now().UTC().Truncate(time.Hour), 30*time.Minute, nil))
	a.sync(ana.me.Id)
	subID := a.fake.subscription("ms-ana").ID

	// A Microsoft recusa a renovação: a conexão pede para conectar de novo.
	a.fake.expireAccess()
	a.fake.mu.Lock()
	a.fake.revoked = true
	a.fake.mu.Unlock()
	if res := a.sync(ana.me.Id); !res.Skipped {
		t.Fatalf("leitura devia ser pulada: %+v", res)
	}
	st := ana.status()
	if st.Status != api.OutlookNeedsReauth || st.LastError == nil || !strings.Contains(*st.LastError, "invalid_grant") ||
		strings.Contains(*st.LastError, "Trace") {
		t.Fatalf("needs_reauth: %+v", st)
	}
	var e api.Error
	ana.decode(ana.do(http.MethodPost, "/api/v1/integrations/outlook/sync", nil, nil), http.StatusConflict, &e)
	if e.Code != "outlook_needs_reauth" {
		t.Fatalf("sync: %+v", e)
	}

	// Conectar de novo volta a funcionar e pede leitura completa.
	a.fake.mu.Lock()
	a.fake.revoked = false
	a.fake.mu.Unlock()
	ana.connect("ms-ana", "Ana", "ana@empresa.com")
	if st := ana.status(); st.Status != api.OutlookConnected {
		t.Fatalf("reconectar: %+v", st)
	}
	var c api.OutlookConnection
	ana.decode(ana.do(http.MethodPost, "/api/v1/integrations/outlook/sync", nil, nil), http.StatusAccepted, &c)
	if res := a.sync(ana.me.Id); !res.Full {
		t.Fatalf("depois de reconectar a leitura é completa: %+v", res)
	}

	// Desconectar cancela a assinatura e apaga as sugestões.
	if res := ana.do(http.MethodDelete, "/api/v1/integrations/outlook", nil, nil); res.StatusCode != http.StatusNoContent {
		t.Fatalf("desconectar: %d", res.StatusCode)
	}
	if st := ana.status(); st.Status != api.OutlookNotConnected {
		t.Fatalf("depois de desconectar: %+v", st)
	}
	if got := ana.suggestions(); len(got) != 0 {
		t.Fatalf("sugestões ficaram: %v", subjects(got))
	}
	if !strings.Contains(strings.Join(a.fake.subCalls, ","), "DELETE ") {
		t.Fatalf("assinatura não foi cancelada: %v (primeira era %s)", a.fake.subCalls, subID)
	}
	if res := a.sync(ana.me.Id); !res.Skipped {
		t.Fatalf("sem conexão a leitura é pulada: %+v", res)
	}
	ana.decode(ana.do(http.MethodPost, "/api/v1/integrations/outlook/sync", nil, nil), http.StatusConflict, &e)
	if e.Code != "outlook_not_connected" {
		t.Fatalf("sync desconectado: %+v", e)
	}
}

func TestNoWebhookOverHTTP(t *testing.T) {
	a := newApp(t, func(c *config.Outlook) { c.WebhookURL = "" })
	ana := a.login("ana@empresa.com")
	ana.connect("ms-ana", "Ana", "ana@empresa.com")
	a.sync(ana.me.Id)
	if len(a.fake.subCalls) != 0 || ana.status().Notifications {
		t.Fatalf("sem webhook não assina: %v", a.fake.subCalls)
	}
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
