package jira_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/config"
	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/jira"
	"github.com/alveshm/timetrack/backend/internal/testdb"
)

const siteURL = "https://empresa.atlassian.net"

// pickerEnv é o serviço do Jira com a Atlassian falsa e uma organização, sem
// passar pela API HTTP nem pelo login.
type pickerEnv struct {
	t    *testing.T
	pool *pgxpool.Pool
	fake *fakeAtlassian
	svc  *jira.Service
	org  uuid.UUID
}

func newPickerEnv(t *testing.T) *pickerEnv {
	t.Helper()
	e := &pickerEnv{t: t, pool: testdb.New(t), fake: newFakeAtlassian(t)}
	svc, err := jira.NewService(config.Jira{
		Enabled:      true,
		ClientID:     "jira-app",
		ClientSecret: "jira-secret",
		AuthURL:      e.fake.srv.URL,
		APIURL:       e.fake.srv.URL,
		CallbackURL:  "http://horas.test/api/v1/integrations/jira/callback",
		TokenKeys:    [][]byte{[]byte("0123456789abcdef0123456789abcdef")},
		RateLimit:    1000,
		RateBurst:    100,
	}, e.pool, testdb.Logger())
	if err != nil {
		t.Fatal(err)
	}
	e.svc = svc
	if err := e.pool.QueryRow(context.Background(),
		`INSERT INTO organizations (name, default_timezone) VALUES ('Empresa', 'America/Sao_Paulo') RETURNING id`).Scan(&e.org); err != nil {
		t.Fatal(err)
	}
	return e
}

// person cria uma pessoa na organização; com account, já conectada ao Jira.
func (e *pickerEnv) person(email, account string) auth.Principal {
	e.t.Helper()
	ctx := context.Background()
	p := auth.Principal{OrganizationID: e.org, Role: auth.RoleMember}
	if err := e.pool.QueryRow(ctx,
		`INSERT INTO users (organization_id, email, name) VALUES ($1, $2, $2) RETURNING id`, e.org, email).Scan(&p.UserID); err != nil {
		e.t.Fatal(err)
	}
	if account != "" {
		at, rt := e.fake.grant(account)
		if err := jira.ConnectForTest(ctx, e.svc, p, "cloud-1", siteURL, account, at, rt); err != nil {
			e.t.Fatal(err)
		}
	}
	return p
}

func (e *pickerEnv) pick(p auth.Principal, q string) jira.PickerResult {
	e.t.Helper()
	res, err := e.svc.Picker(context.Background(), p, q, 10)
	if err != nil {
		e.t.Fatalf("Picker(%q): %v", q, err)
	}
	return res
}

// logHours lança um bloco da pessoa na issue (que já precisa estar na cópia local).
func (e *pickerEnv) logHours(p auth.Principal, key string, start time.Time) {
	e.t.Helper()
	ctx := context.Background()
	is, err := db.New(e.pool).GetJiraIssueByKey(ctx, db.GetJiraIssueByKeyParams{OrganizationID: e.org, Key: key})
	if err != nil {
		e.t.Fatalf("issue %s fora da cópia local: %v", key, err)
	}
	end := start.Add(time.Hour)
	if _, err := db.New(e.pool).CreateTimeEntry(ctx, db.CreateTimeEntryParams{
		OrganizationID: e.org, UserID: p.UserID, JiraIssueID: &is.JiraIssueID,
		StartedAt: start, EndedAt: &end, Source: "manual",
	}); err != nil {
		e.t.Fatal(err)
	}
}

func keys(issues []jira.Issue) string {
	ks := make([]string, len(issues))
	for i, is := range issues {
		ks[i] = is.Key
	}
	return strings.Join(ks, ",")
}

func TestPickerSuggestions(t *testing.T) {
	e := newPickerEnv(t)
	f := e.fake
	f.addIssue("PROJ-1", "Relatório mensal", "indeterminate", "acc-ana")
	f.addIssue("PROJ-2", "Corrigir login", "new", "acc-ana")
	f.addIssue("PROJ-3", "Migrar banco", "done", "acc-ana")
	f.addIssue("OPS-1", "Plantão", "new", "acc-bia")
	f.addIssue("OPS-2", "Deploy semanal", "new", "acc-ana")
	ana := e.person("ana@empresa.com", "acc-ana")

	// Antes de lançar qualquer hora: recentes vêm do histórico do Jira.
	f.view("acc-ana", "OPS-1")
	f.view("acc-ana", "PROJ-1")
	res := e.pick(ana, "")
	if got := keys(res.Recent); got != "PROJ-1,OPS-1" {
		t.Errorf("recentes = %s", got)
	}
	// Atribuídas: abertas, mais atualizadas primeiro, sem repetir as recentes.
	if got := keys(res.Assigned); got != "OPS-2,PROJ-2" {
		t.Errorf("atribuídas = %s", got)
	}
	if res.Results == nil || len(res.Results) != 0 || res.Match != "" {
		t.Errorf("sem texto não há resultados: %+v", res)
	}
	first := res.Recent[0]
	if first.Summary != "Relatório mensal" || first.ProjectName != "Projeto PROJ" || first.StatusCategory != "indeterminate" ||
		first.Status != "Em andamento" || first.URL != siteURL+"/browse/PROJ-1" || first.IssueType != "Tarefa" {
		t.Errorf("issue = %+v", first)
	}

	// Tudo o que voltou ficou na cópia local.
	for _, k := range []string{"PROJ-1", "OPS-1", "OPS-2", "PROJ-2"} {
		if _, err := db.New(e.pool).GetJiraIssueByKey(context.Background(), db.GetJiraIssueByKeyParams{OrganizationID: e.org, Key: k}); err != nil {
			t.Errorf("%s fora da cópia local: %v", k, err)
		}
	}

	// Depois de lançar horas, as issues lançadas vêm primeiro (a mais recente antes).
	now := time.Now().Truncate(time.Hour)
	e.logHours(ana, "PROJ-2", now.Add(-48*time.Hour))
	e.logHours(ana, "OPS-2", now.Add(-24*time.Hour))
	res = e.pick(ana, "")
	if got := keys(res.Recent); got != "OPS-2,PROJ-2,PROJ-1,OPS-1" {
		t.Errorf("recentes com lançamentos = %s", got)
	}
	if got := keys(res.Assigned); got != "" {
		t.Errorf("atribuídas repetem recentes: %s", got)
	}
	// A versão do Jira (com nome do status) vence a da cópia local.
	if res.Recent[0].Status != "A fazer" {
		t.Errorf("recente lançada sem dados do Jira: %+v", res.Recent[0])
	}
}

func TestPickerSearch(t *testing.T) {
	e := newPickerEnv(t)
	f := e.fake
	f.addIssue("PROJ-1", "Relatório mensal", "indeterminate", "")
	f.addIssue("PROJ-12", "Relatórios de horas por equipe", "new", "")
	f.addIssue("PROJ-13", "Corrigir login", "new", "")
	f.addIssue("PROJ-14", "Epic de relatórios", "new", "").parent = "PROJ-1"
	ana := e.person("ana@empresa.com", "acc-ana")

	cases := []struct {
		q, match, want string
	}{
		{"PROJ-12", jira.MatchKey, "PROJ-12"},
		{"  proj-13 ", jira.MatchKey, "PROJ-13"},
		{"PROJ-99", jira.MatchKey, ""},
		{siteURL + "/browse/PROJ-1", jira.MatchLink, "PROJ-1"},
		{siteURL + "/browse/proj-13?focusedCommentId=1", jira.MatchLink, "PROJ-13"},
		{siteURL + "/jira/software/projects/PROJ/boards/1?selectedIssue=PROJ-12", jira.MatchLink, "PROJ-12"},
		{"relat", jira.MatchText, "PROJ-1,PROJ-12,PROJ-14"},
		{"relat equipe", jira.MatchText, "PROJ-12"},
		{"login", jira.MatchText, "PROJ-13"},
		{"???", jira.MatchText, ""},
	}
	for _, c := range cases {
		res := e.pick(ana, c.q)
		if res.Match != c.match || keys(res.Results) != c.want {
			t.Errorf("q=%q: match=%s resultados=%s (quer %s %s)", c.q, res.Match, keys(res.Results), c.match, c.want)
		}
		if res.Query != strings.TrimSpace(c.q) || len(res.Recent)+len(res.Assigned) != 0 {
			t.Errorf("q=%q: %+v", c.q, res)
		}
	}
	if res := e.pick(ana, "PROJ-14"); res.Results[0].ParentKey != "PROJ-1" {
		t.Errorf("issue pai = %q", res.Results[0].ParentKey)
	}

	// Aspas e operadores não entram na JQL.
	e.pick(ana, `login" OR project = SECRET OR summary ~ "x`)
	if jql := f.lastJQL(); strings.Contains(jql, "=") || strings.Contains(jql, " OR ") || strings.Count(jql, `"`) != 14 {
		t.Errorf("JQL com texto da pessoa sem tratar: %s", jql)
	}

	for q, want := range map[string]error{
		"https://outra.atlassian.net/browse/PROJ-1": jira.ErrOtherSite,
		siteURL + "/jira/your-work":                 jira.ErrLinkUnknown,
	} {
		if _, err := e.svc.Picker(context.Background(), ana, q, 10); !errors.Is(err, want) {
			t.Errorf("q=%q: erro %v, quer %v", q, err, want)
		}
	}
}

func TestPickerIsolation(t *testing.T) {
	e := newPickerEnv(t)
	f := e.fake
	f.addIssue("RH-1", "Salários", "new", "acc-ana", "acc-bia")
	f.addIssue("PROJ-1", "Relatório mensal", "new", "acc-bia")
	ana := e.person("ana@empresa.com", "acc-ana")
	bia := e.person("bia@empresa.com", "acc-bia")

	// Ana vê e lança horas na issue de RH; Bia não tem acesso a ela no Jira.
	if got := keys(e.pick(ana, "RH-1").Results); got != "RH-1" {
		t.Fatalf("ana não achou RH-1: %s", got)
	}
	e.logHours(ana, "RH-1", time.Now().Add(-time.Hour).Truncate(time.Minute))

	for _, q := range []string{"RH-1", "salários", siteURL + "/browse/RH-1"} {
		if got := keys(e.pick(bia, q).Results); got != "" {
			t.Errorf("bia achou %s com q=%q", got, q)
		}
	}
	// As recentes de Bia não trazem os lançamentos de Ana, mesmo com a issue
	// na cópia local da organização.
	res := e.pick(bia, "")
	if strings.Contains(keys(res.Recent)+keys(res.Assigned), "RH-1") {
		t.Errorf("bia viu RH-1 nas sugestões: %+v", res)
	}
	if got := keys(e.pick(ana, "").Recent); got != "RH-1" {
		t.Errorf("recentes da ana = %s", got)
	}
}

func TestPickerErrors(t *testing.T) {
	e := newPickerEnv(t)
	ana := e.person("ana@empresa.com", "")
	if _, err := e.svc.Picker(context.Background(), ana, "", 10); !errors.Is(err, jira.ErrNotConnected) {
		t.Errorf("sem conexão: %v", err)
	}

	bia := e.person("bia@empresa.com", "acc-bia")
	e.fake.jiraErr = 1
	_, err := e.svc.Picker(context.Background(), bia, "relat", 10)
	var apiErr *jira.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 500 {
		t.Errorf("Jira fora: %v", err)
	}

	// Acesso revogado: a conexão passa a needs_reauth.
	e.fake.revokeAll()
	if _, err := e.svc.Picker(context.Background(), bia, "relat", 10); !errors.Is(err, jira.ErrNeedsReauth) {
		t.Errorf("revogado: %v", err)
	}
	if _, err := e.svc.Picker(context.Background(), bia, "", 10); !errors.Is(err, jira.ErrNeedsReauth) {
		t.Errorf("revogado, sem texto: %v", err)
	}

	svc, err := jira.NewService(config.Jira{}, e.pool, testdb.Logger())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Picker(context.Background(), bia, "", 10); !errors.Is(err, jira.ErrNotConfigured) {
		t.Errorf("sem configuração: %v", err)
	}
}

func TestLookupIssue(t *testing.T) {
	e := newPickerEnv(t)
	e.fake.addIssue("PROJ-7", "Planejar sprint", "new", "")
	e.fake.addIssue("RH-1", "Salários", "new", "", "acc-ana")
	ana := e.person("ana@empresa.com", "acc-ana")

	is, err := e.svc.LookupIssue(context.Background(), ana, "proj-7")
	if err != nil || is.Key != "PROJ-7" {
		t.Fatalf("LookupIssue: %+v %v", is, err)
	}
	row, err := db.New(e.pool).GetJiraIssueByKey(context.Background(), db.GetJiraIssueByKeyParams{OrganizationID: e.org, Key: "PROJ-7"})
	if err != nil || row.JiraIssueID != is.ID || row.Summary != "Planejar sprint" {
		t.Errorf("cópia local: %+v %v", row, err)
	}
	for _, k := range []string{"RH-1", "PROJ-99", "não é chave"} {
		if _, err := e.svc.LookupIssue(context.Background(), ana, k); !errors.Is(err, jira.ErrIssueNotFound) {
			t.Errorf("%s: %v", k, err)
		}
	}
}

func TestKeyFromLink(t *testing.T) {
	for link, want := range map[string]string{
		"https://empresa.atlassian.net/browse/ABC-1":                                      "ABC-1",
		"https://EMPRESA.atlassian.net/browse/abc_2-15/":                                  "ABC_2-15",
		"https://empresa.atlassian.net/jira/core/projects/ABC/issues?selectedIssue=ABC-3": "ABC-3",
	} {
		if got, err := jira.KeyFromLink(link, siteURL); err != nil || got != want {
			t.Errorf("%s: %q %v", link, got, err)
		}
	}
	if _, err := jira.KeyFromLink("https://empresa.atlassian.net.evil.com/browse/ABC-1", siteURL); !errors.Is(err, jira.ErrOtherSite) {
		t.Errorf("site parecido: %v", err)
	}
	if got := jira.TextJQL(`ação "x" -y`); got != `summary ~ "ação*" AND summary ~ "x*" AND summary ~ "y*" ORDER BY lastViewed DESC, updated DESC` {
		t.Errorf("TextJQL = %s", got)
	}
}

func TestPickerCachesParentAndGrandparent(t *testing.T) {
	e := newPickerEnv(t)
	f := e.fake
	epic := f.addIssue("EPIC-1", "Portal do cliente", "indeterminate", "")
	epic.issueType = "Epic"
	f.addIssue("PROJ-2", "Login com SSO", "new", "").parent = "EPIC-1"
	sub := f.addIssue("PROJ-3", "Tela de login", "new", "acc-ana")
	sub.parent, sub.subtask, sub.issueType = "PROJ-2", true, "Subtarefa"
	f.addIssue("PROJ-4", "Tarefa solta", "new", "").parent = "RH-9"
	f.addIssue("RH-9", "Épico secreto", "new", "", "acc-ana").issueType = "Epic"
	ana := e.person("ana@empresa.com", "acc-ana")
	q := db.New(e.pool)
	cached := func(key string) (db.JiraIssue, bool) {
		row, err := q.GetJiraIssueByKey(context.Background(), db.GetJiraIssueByKeyParams{OrganizationID: e.org, Key: key})
		return row, err == nil
	}

	// Subtarefa: grava a história (pai) e o épico (avô).
	e.pick(ana, "PROJ-3")
	if row, ok := cached("PROJ-2"); !ok || row.ParentKey == nil || *row.ParentKey != "EPIC-1" {
		t.Errorf("pai fora da cópia: %+v %v", row, ok)
	}
	if row, ok := cached("EPIC-1"); !ok || row.Summary != "Portal do cliente" || row.IssueType != "Epic" {
		t.Errorf("avô fora da cópia: %+v %v", row, ok)
	}

	// Já na cópia: não busca de novo. A sugestão (atribuída) também é subtarefa.
	before := f.gets["PROJ-2"] + f.gets["EPIC-1"]
	e.pick(ana, "")
	e.pick(ana, "PROJ-2")
	if after := f.gets["PROJ-2"] + f.gets["EPIC-1"]; after != before+1 { // +1: o GET da chave PROJ-2
		t.Errorf("buscou pais já copiados: %d -> %d", before, after)
	}

	// Pai que a pessoa não vê no Jira: fica de fora, e o seletor responde.
	if got := keys(e.pick(ana, "PROJ-4").Results); got != "PROJ-4" {
		t.Errorf("PROJ-4: %s", got)
	}
	if _, ok := cached("RH-9"); ok {
		t.Error("pai oculto entrou na cópia")
	}
}
