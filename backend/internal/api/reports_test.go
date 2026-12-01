package api_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/google/uuid"

	"github.com/alveshm/timetrack/backend/internal/api"
	"github.com/alveshm/timetrack/backend/internal/db"
)

// O decodificador de CSV do kin-openapi só entende vírgula; o contrato diz só
// que o corpo é texto, então a validação lê o CSV como string.
func init() {
	openapi3filter.RegisterBodyDecoder("text/csv", func(body io.Reader, _ http.Header, _ *openapi3.SchemaRef, _ openapi3filter.EncodingFn) (any, error) {
		b, err := io.ReadAll(body)
		return string(b), err
	})
}

// issue grava uma issue na cópia local do Jira.
func (a *app) issue(org uuid.UUID, id int, key, typ, parent string) {
	a.t.Helper()
	project, _, _ := strings.Cut(key, "-")
	var parentKey *string
	if parent != "" {
		parentKey = &parent
	}
	if _, err := db.New(a.pool).UpsertJiraIssue(context.Background(), db.UpsertJiraIssueParams{
		OrganizationID: org, JiraIssueID: fmt.Sprint(id), Key: key, Summary: "Título " + key,
		ProjectKey: project, ProjectName: "Projeto " + project, IssueType: typ,
		StatusCategory: "indeterminate", ParentKey: parentKey, UpdatedAt: time.Now(),
	}); err != nil {
		a.t.Fatal(err)
	}
}

func (a *app) exec(sql string, args ...any) {
	a.t.Helper()
	if _, err := a.pool.Exec(context.Background(), sql, args...); err != nil {
		a.t.Fatal(err)
	}
}

// lança cria um bloco pela API e devolve a duração em minutos.
func (p *person) lanca(body map[string]any) {
	p.app.t.Helper()
	p.do(http.MethodPost, "/time-entries", body, nil).want(http.StatusCreated)
}

func reportPath(base string, from, to time.Time, query ...string) string {
	q := url.Values{"from": {from.Format(time.RFC3339)}, "to": {to.Format(time.RFC3339)}}
	for i := 0; i+1 < len(query); i += 2 {
		q.Add(query[i], query[i+1])
	}
	return base + "?" + q.Encode()
}

func (p *person) report(from, to time.Time, query ...string) api.HoursReport {
	p.app.t.Helper()
	var r api.HoursReport
	p.do(http.MethodGet, reportPath("/reports/hours", from, to, query...), nil, nil).want(http.StatusOK).decode(&r)
	sum, n := 0, 0
	for _, row := range r.Rows {
		sum += row.Minutes
		n += row.EntryCount
	}
	if sum != r.TotalMinutes || n != r.EntryCount {
		p.app.t.Fatalf("linhas somam %d min/%d lançamentos, total diz %d/%d", sum, n, r.TotalMinutes, r.EntryCount)
	}
	return r
}

func rowLabel(r api.HoursReportRow) string {
	var parts []string
	if r.User != nil {
		parts = append(parts, r.User.Email)
	}
	if r.Project != nil {
		parts = append(parts, r.Project.Key)
	}
	if r.Epic != nil {
		parts = append(parts, "épico "+r.Epic.Key)
	}
	if r.Issue != nil {
		parts = append(parts, r.Issue.Key)
	}
	if r.Activity != nil {
		parts = append(parts, "atividade "+r.Activity.Name)
	}
	return strings.Join(parts, " / ")
}

// wantRows confere as linhas, na ordem, no formato "rótulo=minutos".
func wantRows(t *testing.T, r api.HoursReport, want ...string) {
	t.Helper()
	var got []string
	for _, row := range r.Rows {
		got = append(got, fmt.Sprintf("%s=%d", rowLabel(row), row.Minutes))
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("linhas:\n%s\nesperava:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestHoursReportTotals monta um conjunto conhecido e confere que os totais
// batem com os lançamentos em cada agrupamento.
func TestHoursReportTotals(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.test")
	org := ana.me.Organization.Id
	a.issue(org, 1, "PROJ-10", "Epic", "")
	a.issue(org, 2, "PROJ-11", "Story", "PROJ-10")
	a.issue(org, 3, "PROJ-12", "Subtarefa", "PROJ-11")
	a.issue(org, 4, "PROJ-13", "Task", "")
	a.issue(org, 5, "OUT-2", "Story", "OUT-1") // épico fora da cópia local
	act, err := db.New(a.pool).CreateActivity(context.Background(), db.CreateActivityParams{OrganizationID: org, Name: "Treinamento"})
	if err != nil {
		t.Fatal(err)
	}

	ana.lanca(newEntry("PROJ-10", at(8, 0), at(9, 0)))                                             // 60, épico direto
	ana.lanca(newEntry("PROJ-11", at(9, 0), at(10, 30)))                                           // 90, história do épico
	ana.lanca(newEntry("PROJ-12", at(10, 30), at(11, 0)))                                          // 30, subtarefa: épico é o avô
	ana.lanca(newEntry("PROJ-13", at(11, 0), at(11, 45)))                                          // 45, sem épico
	ana.lanca(newEntry("OUT-2", at(13, 0), at(15, 0)))                                             // 120
	ana.lanca(map[string]any{"activityId": act.ID, "startedAt": at(15, 0), "endedAt": at(15, 20)}) // 20
	// Cruza o fim do dia: só 30 min ficam dentro de 1º/12.
	ana.lanca(newEntry("PROJ-13", at(23, 30), at(24, 30)))
	// Excluído e timer rodando não contam.
	ana.lanca(newEntry("PROJ-13", at(16, 0), at(17, 0)))
	a.exec(`UPDATE time_entries SET deleted_at = now() WHERE started_at = $1`, at(16, 0))
	a.exec(`INSERT INTO time_entries (organization_id, user_id, jira_issue_id, started_at, source)
	        VALUES ($1, $2, '4', $3, 'timer')`, org, ana.me.Id, at(25, 0))

	day, next := at(0, 0), at(24, 0)
	const total = 60 + 90 + 30 + 45 + 120 + 20 + 30

	r := ana.report(day, next)
	if r.TotalMinutes != total || r.EntryCount != 7 {
		t.Fatalf("total %d min, %d lançamentos, escopo %s", r.TotalMinutes, r.EntryCount, r.Scope)
	}
	wantRows(t, r, "OUT=120", "PROJ=255", "atividade Treinamento=20")
	if r.Rows[1].Project.Name != "Projeto PROJ" {
		t.Fatalf("nome do projeto: %+v", r.Rows[1].Project)
	}

	r = ana.report(day, next, "groupBy", "epic")
	wantRows(t, r, "épico OUT-1=120", "épico PROJ-10=180", "=75", "atividade Treinamento=20")
	if r.Rows[0].Epic.Summary != "" || r.Rows[1].Epic.Summary != "Título PROJ-10" {
		t.Fatalf("títulos dos épicos: %+v %+v", r.Rows[0].Epic, r.Rows[1].Epic)
	}

	r = ana.report(day, next, "groupBy", "project", "groupBy", "issue")
	wantRows(t, r, "OUT / OUT-2=120", "PROJ / PROJ-10=60", "PROJ / PROJ-11=90", "PROJ / PROJ-12=30",
		"PROJ / PROJ-13=75", "atividade Treinamento=20")

	r = ana.report(day, next, "groupBy", "user", "projectKey", "proj")
	wantRows(t, r, "ana@empresa.test=255")

	// A semana inteira pega o bloco que cruzou a meia-noite completo.
	r = ana.report(day, day.AddDate(0, 0, 7))
	if r.TotalMinutes != total+30 {
		t.Fatalf("semana: %d min, esperava %d", r.TotalMinutes, total+30)
	}

	// Conferência independente: soma de duration_min dos lançamentos fechados do dia.
	var fromDB int
	if err := a.pool.QueryRow(context.Background(), `
		SELECT coalesce(sum(duration_min), 0) FROM time_entries
		WHERE user_id = $1 AND deleted_at IS NULL AND ended_at IS NOT NULL
		  AND started_at >= $2 AND ended_at <= $3`, ana.me.Id, day, next).Scan(&fromDB); err != nil {
		t.Fatal(err)
	}
	if fromDB+30 != total {
		t.Fatalf("banco soma %d dentro do dia (+30 cortados), relatório %d", fromDB, total)
	}
}

// TestHoursReportScope: cada um vê só o que pode, e nada de outra organização.
func TestHoursReportScope(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.test") // primeira pessoa: admin
	bia := a.login("bia@empresa.test")
	caio := a.login("caio@empresa.test")
	org := ana.me.Organization.Id
	a.issue(org, 1, "PROJ-1", "Task", "")
	ana.lanca(newEntry("PROJ-1", at(8, 0), at(9, 0)))
	bia.lanca(newEntry("PROJ-1", at(8, 0), at(10, 0)))
	caio.lanca(newEntry("PROJ-1", at(8, 0), at(11, 0)))
	a.exec(`UPDATE users SET role = 'admin' WHERE id = $1`, ana.me.Id)
	a.exec(`UPDATE users SET role = 'member' WHERE id <> $1`, ana.me.Id)

	// Outra organização com horas no mesmo dia.
	other := uuid.New()
	stranger := uuid.New()
	a.exec(`INSERT INTO organizations (id, name) VALUES ($1, 'Outra')`, other)
	a.exec(`INSERT INTO users (id, organization_id, email, name) VALUES ($1, $2, 'x@outra.test', 'X')`, stranger, other)
	a.exec(`INSERT INTO jira_issues (organization_id, jira_issue_id, key, summary, project_key, project_name,
	        issue_type, status_category, updated_at) VALUES ($1, '1', 'PROJ-1', 's', 'PROJ', 'P', 'Task', 'new', now())`, other)
	a.exec(`INSERT INTO time_entries (organization_id, user_id, jira_issue_id, started_at, ended_at)
	        VALUES ($1, $2, '1', $3, $4)`, other, stranger, at(8, 0), at(20, 0))

	day, next := at(0, 0), at(24, 0)
	by := []string{"groupBy", "user"}

	r := caio.report(day, next, by...)
	if r.Scope != api.Self {
		t.Fatalf("escopo %s", r.Scope)
	}
	wantRows(t, r, "caio@empresa.test=180")
	caio.do(http.MethodGet, reportPath("/reports/hours", day, next, "userId", bia.me.Id.String()), nil, nil).
		wantError(http.StatusForbidden, "forbidden")
	caio.do(http.MethodGet, reportPath("/reports/hours.csv", day, next, "userId", bia.me.Id.String()), nil, nil).
		wantError(http.StatusForbidden, "forbidden")

	// Bia é gestora de uma equipe com o Caio: vê os dois, não a Ana.
	team := uuid.New()
	a.exec(`INSERT INTO teams (id, organization_id, name) VALUES ($1, $2, 'Dev')`, team, org)
	a.exec(`INSERT INTO team_members (team_id, user_id, is_manager) VALUES ($1, $2, true), ($1, $3, false)`,
		team, bia.me.Id, caio.me.Id)
	r = bia.report(day, next, by...)
	if r.Scope != api.Teams {
		t.Fatalf("escopo %s", r.Scope)
	}
	wantRows(t, r, "bia@empresa.test=120", "caio@empresa.test=180")
	wantRows(t, bia.report(day, next, "groupBy", "user", "userId", caio.me.Id.String()), "caio@empresa.test=180")
	bia.do(http.MethodGet, reportPath("/reports/hours", day, next, "userId", ana.me.Id.String()), nil, nil).
		wantError(http.StatusForbidden, "forbidden")

	// Caio, membro comum da equipe, continua vendo só a si.
	wantRows(t, caio.report(day, next, by...), "caio@empresa.test=180")

	// Admin vê a organização toda, nunca a outra.
	r = ana.report(day, next, by...)
	if r.Scope != api.Organization {
		t.Fatalf("escopo %s", r.Scope)
	}
	wantRows(t, r, "ana@empresa.test=60", "bia@empresa.test=120", "caio@empresa.test=180")
	wantRows(t, ana.report(day, next, "groupBy", "user", "userId", stranger.String()))
}

func TestHoursReportCSV(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.test")
	org := ana.me.Organization.Id
	a.issue(org, 1, "PROJ-1", "Task", "")
	a.exec(`UPDATE jira_issues SET summary = '=HYPERLINK("x"); "aspas"' WHERE key = 'PROJ-1'`)
	act, err := db.New(a.pool).CreateActivity(context.Background(), db.CreateActivityParams{OrganizationID: org, Name: "Reunião"})
	if err != nil {
		t.Fatal(err)
	}
	ana.lanca(newEntry("PROJ-1", at(8, 0), at(9, 30)))
	ana.lanca(map[string]any{"activityId": act.ID, "startedAt": at(10, 0), "endedAt": at(10, 15)})

	res := ana.do(http.MethodGet, reportPath("/reports/hours.csv", at(0, 0), at(24, 0), "groupBy", "issue"), nil, nil).
		want(http.StatusOK)
	if ct := res.header.Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("Content-Type %q", ct)
	}
	if cd := res.header.Get("Content-Disposition"); cd != `attachment; filename="horas-2026-12-01-a-2026-12-02.csv"` {
		t.Fatalf("Content-Disposition %q", cd)
	}
	want := "\uFEFF" +
		"Issue;Título;Atividade interna;Horas;Minutos;Lançamentos\r\n" +
		`PROJ-1;"'=HYPERLINK(""x""); ""aspas""";;1,50;90;1` + "\r\n" +
		";;Reunião;0,25;15;1\r\n" +
		"Total;;;1,75;105;2\r\n"
	if string(res.body) != want {
		t.Fatalf("CSV:\n%q\nesperava:\n%q", res.body, want)
	}
}

func TestHoursReportValidation(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.test")
	day := at(0, 0)
	for name, path := range map[string]string{
		"fim antes":        reportPath("/reports/hours", day, day),
		"mais de um ano":   reportPath("/reports/hours", day, day.AddDate(1, 0, 2)),
		"groupBy repetido": reportPath("/reports/hours", day, day.AddDate(0, 0, 1), "groupBy", "user", "groupBy", "user"),
		"groupBy inválido": reportPath("/reports/hours", day, day.AddDate(0, 0, 1), "groupBy", "dia"),
		"csv inválido":     reportPath("/reports/hours.csv", day, day),
	} {
		t.Run(name, func(t *testing.T) {
			ana.do(http.MethodGet, path, nil, nil).want(http.StatusBadRequest)
		})
	}
	// Um ano inteiro pode.
	ana.report(day, day.AddDate(1, 0, 0))

	anon := &person{app: a, client: http.DefaultClient}
	anon.do(http.MethodGet, reportPath("/reports/hours", day, day.AddDate(0, 0, 1)), nil, nil).
		wantError(http.StatusUnauthorized, "unauthenticated")
	anon.do(http.MethodGet, reportPath("/reports/hours.csv", day, day.AddDate(0, 0, 1)), nil, nil).
		wantError(http.StatusUnauthorized, "unauthenticated")
}
