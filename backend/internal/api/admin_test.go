package api_test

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

// testApp é a API completa (roteador, login no modo de desenvolvimento e
// handlers) sobre um banco novo.
type testApp struct {
	t    *testing.T
	pool *pgxpool.Pool
	srv  *httptest.Server
}

func newTestApp(t *testing.T) *testApp {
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
	srv := httptest.NewServer(httpserver.New(logger, api.NewServer(pool, db.New(pool), true), auth.New(cfg, pool, logger)))
	t.Cleanup(srv.Close)
	return &testApp{t: t, pool: pool, srv: srv}
}

// client é um navegador logado como uma pessoa.
type client struct {
	t    *testing.T
	app  *testApp
	http *http.Client
	me   api.Me
}

// login entra pelo formulário de desenvolvimento. role vazio mantém o papel do banco.
func (a *testApp) login(email, role string) *client {
	a.t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &client{t: a.t, app: a, http: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}}
	form := url.Values{"email": {email}, "name": {email}, "role": {role}}
	res, err := c.http.Post(a.srv.URL+"/api/v1/auth/dev-login", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
	if err != nil {
		a.t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		a.t.Fatalf("login de %s: status %d", email, res.StatusCode)
	}
	if status := c.call(http.MethodGet, "/me", nil, &c.me); status != http.StatusOK {
		a.t.Fatalf("GET /me: status %d", status)
	}
	return c
}

// call faz a requisição com o token anti-CSRF, decodifica a resposta em out
// (se não for nil) e devolve o status.
func (c *client) call(method, path string, body any, out any) int {
	c.t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.app.srv.URL+"/api/v1"+path, r)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", c.me.CsrfToken)
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			c.t.Fatalf("%s %s: %v (%s)", method, path, err, raw)
		}
	}
	return res.StatusCode
}

func expectStatus(t *testing.T, what string, got, want int) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: status %d, queria %d", what, got, want)
	}
}

func TestActivities(t *testing.T) {
	a := newTestApp(t)
	admin := a.login("ana@empresa.com", "") // primeira pessoa vira admin
	member := a.login("bia@empresa.com", "")
	if admin.me.Role != api.Admin || member.me.Role != api.Member {
		t.Fatalf("papéis: admin=%s membro=%s", admin.me.Role, member.me.Role)
	}

	var reuniao api.Activity
	expectStatus(t, "criar", admin.call("POST", "/activities", api.ActivityCreate{Name: "  Reunião interna  "}, &reuniao), 201)
	if reuniao.Name != "Reunião interna" || reuniao.Billable || !reuniao.Active {
		t.Fatalf("atividade criada: %+v", reuniao)
	}
	billable := true
	var treino api.Activity
	expectStatus(t, "criar cobrável", admin.call("POST", "/activities", api.ActivityCreate{Name: "Treinamento", Billable: &billable}, &treino), 201)

	var e api.Error
	expectStatus(t, "nome repetido", admin.call("POST", "/activities", api.ActivityCreate{Name: "Treinamento"}, &e), 409)
	expectStatus(t, "nome vazio", admin.call("POST", "/activities", api.ActivityCreate{Name: "   "}, &e), 400)
	expectStatus(t, "membro não cria", member.call("POST", "/activities", api.ActivityCreate{Name: "Outra"}, &e), 403)

	off := false
	expectStatus(t, "membro não altera", member.call("PATCH", "/activities/"+treino.Id.String(), api.ActivityUpdate{Active: &off}, &e), 403)
	var updated api.Activity
	expectStatus(t, "desativar", admin.call("PATCH", "/activities/"+treino.Id.String(), api.ActivityUpdate{Active: &off}, &updated), 200)
	if updated.Active || !updated.Billable || updated.Name != "Treinamento" {
		t.Fatalf("PATCH mudou o que não devia: %+v", updated)
	}
	name := "Reunião interna"
	expectStatus(t, "renomear para nome existente", admin.call("PATCH", "/activities/"+treino.Id.String(), api.ActivityUpdate{Name: &name}, &e), 409)
	expectStatus(t, "atividade inexistente", admin.call("PATCH", "/activities/"+uuid.NewString(), api.ActivityUpdate{Active: &off}, &e), 404)

	var list api.ActivityList
	expectStatus(t, "membro lista", member.call("GET", "/activities", nil, &list), 200)
	if len(list.Items) != 1 || list.Items[0].Id != reuniao.Id {
		t.Fatalf("membro devia ver só a ativa: %+v", list.Items)
	}
	expectStatus(t, "membro pede desativadas", member.call("GET", "/activities?includeInactive=true", nil, &e), 403)
	expectStatus(t, "admin lista tudo", admin.call("GET", "/activities?includeInactive=true", nil, &list), 200)
	if len(list.Items) != 2 {
		t.Fatalf("admin devia ver as duas: %+v", list.Items)
	}

	assertAudit(t, a.pool, treino.Id, []string{"create", "update"})
}

func TestUsers(t *testing.T) {
	a := newTestApp(t)
	admin := a.login("ana@empresa.com", "")
	member := a.login("bia@empresa.com", "")

	var e api.Error
	expectStatus(t, "membro não lista", member.call("GET", "/users", nil, &e), 403)

	// Cadastro antes do primeiro acesso: o login liga a conta pelo e-mail.
	mgr := api.Manager
	var caio api.User
	expectStatus(t, "cadastrar", admin.call("POST", "/users", api.UserCreate{Email: "Caio@empresa.com", Name: "Caio", Role: &mgr}, &caio), 201)
	if caio.Linked || caio.Role != api.Manager || caio.Timezone != "America/Sao_Paulo" || !caio.Active {
		t.Fatalf("pessoa cadastrada: %+v", caio)
	}
	expectStatus(t, "e-mail repetido", admin.call("POST", "/users", api.UserCreate{Email: "caio@EMPRESA.com", Name: "Outro"}, &e), 409)
	expectStatus(t, "e-mail inválido", admin.call("POST", "/users", api.UserCreate{Email: "caio", Name: "Caio"}, &e), 400)
	badTZ := "Marte/Olympus"
	expectStatus(t, "fuso inválido", admin.call("POST", "/users", api.UserCreate{Email: "d@empresa.com", Name: "D", Timezone: &badTZ}, &e), 400)

	caioSession := a.login("caio@empresa.com", "")
	if caioSession.me.Id != caio.Id || caioSession.me.Role != api.Manager {
		t.Fatalf("login não ligou ao cadastro: %+v", caioSession.me)
	}

	// Mudar papel e fuso.
	tz := "Europe/Lisbon"
	var updated api.User
	expectStatus(t, "mudar fuso", admin.call("PATCH", "/users/"+member.me.Id.String(), api.UserUpdate{Timezone: &tz}, &updated), 200)
	if updated.Timezone != tz || updated.Role != api.Member || !updated.Linked {
		t.Fatalf("PATCH: %+v", updated)
	}

	// Desativar encerra as sessões na hora.
	off := false
	expectStatus(t, "desativar", admin.call("PATCH", "/users/"+member.me.Id.String(), api.UserUpdate{Active: &off}, &updated), 200)
	expectStatus(t, "sessão de quem foi desativado", member.call("GET", "/me", nil, nil), 401)

	// O admin não se tranca para fora.
	memberRole := api.Member
	expectStatus(t, "tirar o próprio admin", admin.call("PATCH", "/users/"+admin.me.Id.String(), api.UserUpdate{Role: &memberRole}, &e), 409)
	expectStatus(t, "se desativar", admin.call("PATCH", "/users/"+admin.me.Id.String(), api.UserUpdate{Active: &off}, &e), 409)
	if e.Code != "self_lockout" {
		t.Fatalf("código: %s", e.Code)
	}

	var list api.UserList
	expectStatus(t, "listar", admin.call("GET", "/users", nil, &list), 200)
	if len(list.Items) != 3 {
		t.Fatalf("pessoas: %+v", list.Items)
	}
	assertAudit(t, a.pool, member.me.Id, []string{"update", "update"})
}

func TestTeams(t *testing.T) {
	a := newTestApp(t)
	admin := a.login("ana@empresa.com", "")
	bia := a.login("bia@empresa.com", "")

	var e api.Error
	expectStatus(t, "membro não cria", bia.call("POST", "/teams", api.TeamInput{Name: "Produto"}, &e), 403)

	var team api.Team
	expectStatus(t, "criar", admin.call("POST", "/teams", api.TeamInput{Name: "Produto"}, &team), 201)
	if team.Name != "Produto" || len(team.Members) != 0 {
		t.Fatalf("equipe: %+v", team)
	}
	expectStatus(t, "nome repetido", admin.call("POST", "/teams", api.TeamInput{Name: "Produto"}, &e), 409)

	base := "/teams/" + team.Id.String()
	expectStatus(t, "pôr a Bia", admin.call("PUT", base+"/members/"+bia.me.Id.String(), api.TeamMemberInput{IsManager: false}, &team), 200)
	expectStatus(t, "pôr a Ana como gestora", admin.call("PUT", base+"/members/"+admin.me.Id.String(), api.TeamMemberInput{IsManager: true}, &team), 200)
	if len(team.Members) != 2 || team.Members[0].Name != "ana@empresa.com" || !team.Members[0].IsManager || team.Members[1].IsManager {
		t.Fatalf("membros: %+v", team.Members)
	}
	expectStatus(t, "Bia vira gestora", admin.call("PUT", base+"/members/"+bia.me.Id.String(), api.TeamMemberInput{IsManager: true}, &team), 200)
	if len(team.Members) != 2 || !team.Members[1].IsManager {
		t.Fatalf("membros: %+v", team.Members)
	}
	expectStatus(t, "pessoa inexistente", admin.call("PUT", base+"/members/"+uuid.NewString(), api.TeamMemberInput{}, &e), 404)

	expectStatus(t, "renomear", admin.call("PATCH", base, api.TeamInput{Name: "Plataforma"}, &team), 200)
	if team.Name != "Plataforma" || len(team.Members) != 2 {
		t.Fatalf("renomeada: %+v", team)
	}
	expectStatus(t, "tirar a Bia", admin.call("DELETE", base+"/members/"+bia.me.Id.String(), nil, &team), 200)
	if len(team.Members) != 1 {
		t.Fatalf("membros: %+v", team.Members)
	}
	expectStatus(t, "tirar de novo", admin.call("DELETE", base+"/members/"+bia.me.Id.String(), nil, &e), 404)

	var list api.TeamList
	expectStatus(t, "listar", admin.call("GET", "/teams", nil, &list), 200)
	if len(list.Items) != 1 || len(list.Items[0].Members) != 1 {
		t.Fatalf("lista: %+v", list.Items)
	}
	expectStatus(t, "apagar", admin.call("DELETE", base, nil, nil), 204)
	expectStatus(t, "apagar de novo", admin.call("DELETE", base, nil, &e), 404)
	assertAudit(t, a.pool, team.Id, []string{"create", "put_member", "put_member", "put_member", "update", "remove_member", "delete"})
}

// TestAdminIsolation prova que um admin não lê nem altera nada de outra organização.
func TestAdminIsolation(t *testing.T) {
	a := newTestApp(t)
	admin := a.login("ana@empresa.com", "")
	ctx := context.Background()
	q := db.New(a.pool)

	other, err := q.CreateOrganization(ctx, db.CreateOrganizationParams{Name: "Outra", DefaultTimezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	otherUser, err := q.CreateUser(ctx, db.CreateUserParams{OrganizationID: other.ID, Email: "zeca@outra.com", Name: "Zeca", Timezone: "UTC", Role: "member"})
	if err != nil {
		t.Fatal(err)
	}
	otherActivity, err := q.CreateActivity(ctx, db.CreateActivityParams{OrganizationID: other.ID, Name: "Segredo"})
	if err != nil {
		t.Fatal(err)
	}
	otherTeam, err := q.CreateTeam(ctx, db.CreateTeamParams{OrganizationID: other.ID, Name: "Deles"})
	if err != nil {
		t.Fatal(err)
	}
	var myTeam api.Team
	expectStatus(t, "criar equipe", admin.call("POST", "/teams", api.TeamInput{Name: "Nossa"}, &myTeam), 201)

	var acts api.ActivityList
	admin.call("GET", "/activities?includeInactive=true", nil, &acts)
	var users api.UserList
	admin.call("GET", "/users", nil, &users)
	var teams api.TeamList
	admin.call("GET", "/teams", nil, &teams)
	if len(acts.Items) != 0 || len(users.Items) != 1 || len(teams.Items) != 1 {
		t.Fatalf("vazou dado de outra organização: %d atividades, %d pessoas, %d equipes", len(acts.Items), len(users.Items), len(teams.Items))
	}

	off := false
	name := "Invadido"
	var e api.Error
	expectStatus(t, "atividade de outra org", admin.call("PATCH", "/activities/"+otherActivity.ID.String(), api.ActivityUpdate{Name: &name}, &e), 404)
	expectStatus(t, "pessoa de outra org", admin.call("PATCH", "/users/"+otherUser.ID.String(), api.UserUpdate{Active: &off}, &e), 404)
	expectStatus(t, "renomear equipe de outra org", admin.call("PATCH", "/teams/"+otherTeam.ID.String(), api.TeamInput{Name: name}, &e), 404)
	expectStatus(t, "apagar equipe de outra org", admin.call("DELETE", "/teams/"+otherTeam.ID.String(), nil, &e), 404)
	expectStatus(t, "pôr alguém em equipe de outra org", admin.call("PUT", "/teams/"+otherTeam.ID.String()+"/members/"+admin.me.Id.String(), api.TeamMemberInput{}, &e), 404)
	expectStatus(t, "pôr pessoa de outra org na minha equipe", admin.call("PUT", "/teams/"+myTeam.Id.String()+"/members/"+otherUser.ID.String(), api.TeamMemberInput{}, &e), 404)

	// Nada mudou do outro lado.
	act, _ := q.GetActivity(ctx, db.GetActivityParams{OrganizationID: other.ID, ID: otherActivity.ID})
	u, _ := q.GetUserInOrganization(ctx, db.GetUserInOrganizationParams{OrganizationID: other.ID, ID: otherUser.ID})
	tm, err := q.GetTeam(ctx, db.GetTeamParams{OrganizationID: other.ID, ID: otherTeam.ID})
	if act.Name != "Segredo" || !u.Active || err != nil || tm.Name != "Deles" {
		t.Fatalf("outra organização foi alterada: %+v %+v %+v %v", act, u, tm, err)
	}
}

// assertAudit confere as ações gravadas em audit_log para a entidade, em ordem.
func assertAudit(t *testing.T, pool *pgxpool.Pool, id uuid.UUID, want []string) {
	t.Helper()
	rows, err := pool.Query(context.Background(), "SELECT action FROM audit_log WHERE entity_id = $1 ORDER BY at, id", id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("auditoria: %v, queria %v", got, want)
	}
}
