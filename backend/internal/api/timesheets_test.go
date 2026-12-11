package api_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/alveshm/timetrack/backend/internal/api"
)

// Aprovação semanal (M15). A semana de at() (terça, 1º/12/2026) começa na
// segunda 30/11 no fuso padrão das pessoas (America/Sao_Paulo).
const (
	thisWeek = "2026-11-30"
	nextWeek = "2026-12-07"
)

// team cria uma equipe com o gestor e os membros.
func (a *app) team(name string, manager *person, members ...*person) {
	a.t.Helper()
	id := uuid.New()
	a.exec("INSERT INTO teams (id, organization_id, name) VALUES ($1, $2, $3)", id, manager.me.Organization.Id, name)
	a.exec("INSERT INTO team_members (team_id, user_id, is_manager) VALUES ($1, $2, true)", id, manager.me.Id)
	for _, m := range members {
		a.exec("INSERT INTO team_members (team_id, user_id) VALUES ($1, $2)", id, m.me.Id)
	}
}

func (r response) sheet() api.Timesheet {
	r.t.Helper()
	var s api.Timesheet
	r.decode(&s)
	return s
}

func teamPath(p *person, week, action string) string {
	path := "/team-timesheets/" + p.me.Id.String() + "/" + week
	if action != "" {
		path += "/" + action
	}
	return path
}

func TestTimesheetFlow(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.test")
	bia := a.login("bia@empresa.test")
	caio := a.login("caio@empresa.test")
	// A primeira pessoa a entrar vira admin; aqui todos começam como membros.
	a.exec("UPDATE users SET role = 'member'")
	s := a.seed(ana.me.Organization.Id)
	a.team("Produto", bia, ana)

	// Rascunho: sem linha em timesheets.
	got := ana.do(http.MethodGet, "/timesheets/"+thisWeek, nil, nil).want(http.StatusOK).sheet()
	if got.Status != api.TimesheetDraft || got.EntryCount != 0 || got.Timezone != "America/Sao_Paulo" {
		t.Fatalf("semana vazia: %+v", got)
	}
	ana.do(http.MethodGet, "/timesheets/2026-12-01", nil, nil).wantError(http.StatusBadRequest, "invalid_request")
	ana.do(http.MethodPost, "/timesheets/"+thisWeek+"/submit", nil, nil).wantError(http.StatusUnprocessableEntity, "empty_week")

	e1 := ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(12, 0), at(14, 0)), nil).want(http.StatusCreated).entry()
	ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(15, 0), at(15, 30)), nil).want(http.StatusCreated)
	// Segunda 7/12 já é a semana seguinte.
	other := ana.do(http.MethodPost, "/time-entries",
		newEntry(s.issueKey, at(12, 0).AddDate(0, 0, 6), at(13, 0).AddDate(0, 0, 6)), nil).want(http.StatusCreated).entry()

	got = ana.do(http.MethodPost, "/timesheets/"+thisWeek+"/submit", nil, nil).want(http.StatusOK).sheet()
	if got.Status != api.TimesheetSubmitted || got.EntryCount != 2 || got.TotalMin != 150 || got.SubmittedAt == nil {
		t.Fatalf("envio: %+v", got)
	}
	for _, e := range got.Entries {
		if e.Status != api.Submitted {
			t.Fatalf("bloco %s com status %s depois do envio", e.Id, e.Status)
		}
	}
	ana.do(http.MethodPost, "/timesheets/"+thisWeek+"/submit", nil, nil).wantError(http.StatusConflict, "already_submitted")

	// Semana enviada trava: nada entra, muda ou sai. A semana seguinte segue livre.
	ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(18, 0), at(19, 0)), nil).wantError(http.StatusConflict, "locked")
	cur := ana.do(http.MethodGet, "/time-entries/"+e1.Id.String(), nil, nil).want(http.StatusOK).entry()
	ana.do(http.MethodPatch, "/time-entries/"+e1.Id.String(), map[string]any{"description": "x"},
		map[string]string{"If-Match": fmt.Sprintf("%q", fmt.Sprint(cur.Version))}).wantError(http.StatusConflict, "locked")
	ana.do(http.MethodDelete, "/time-entries/"+e1.Id.String(), nil, nil).wantError(http.StatusConflict, "locked")
	// Arrastar um bloco da semana livre para dentro da travada também não pode.
	ana.do(http.MethodPatch, "/time-entries/"+other.Id.String(),
		map[string]any{"startedAt": at(16, 0), "endedAt": at(17, 0)},
		map[string]string{"If-Match": fmt.Sprintf("%q", fmt.Sprint(other.Version))}).wantError(http.StatusConflict, "locked")
	ana.do(http.MethodPost, "/time-entries/bulk", map[string]any{"items": []any{
		newEntry(s.issueKey, at(9, 0).AddDate(0, 0, 7), at(10, 0).AddDate(0, 0, 7)),
		newEntry(s.issueKey, at(20, 0), at(21, 0)),
	}}, nil).wantError(http.StatusConflict, "locked")

	// Gestor vê a equipe; quem não é gestor não vê ninguém.
	var list api.TeamTimesheetList
	bia.do(http.MethodGet, "/team-timesheets?weekStart="+thisWeek, nil, nil).want(http.StatusOK).decode(&list)
	if len(list.Items) != 1 || list.Items[0].User.Id != ana.me.Id || list.Items[0].Status != api.TimesheetSubmitted || list.Items[0].TotalMin != 150 {
		t.Fatalf("lista do gestor: %+v", list)
	}
	caio.do(http.MethodGet, "/team-timesheets?weekStart="+thisWeek, nil, nil).want(http.StatusOK).decode(&list)
	if len(list.Items) != 0 {
		t.Fatalf("quem não é gestor viu %+v", list.Items)
	}
	bia.do(http.MethodGet, "/team-timesheets?weekStart=2026-12-02", nil, nil).wantError(http.StatusBadRequest, "invalid_request")

	// Isolamento: fora da equipe não lê nem aprova; ninguém aprova a si mesmo.
	caio.do(http.MethodGet, teamPath(ana, thisWeek, ""), nil, nil).wantError(http.StatusForbidden, "forbidden")
	caio.do(http.MethodPost, teamPath(ana, thisWeek, "approve"), map[string]any{}, nil).wantError(http.StatusForbidden, "forbidden")
	ana.do(http.MethodPost, teamPath(ana, thisWeek, "approve"), map[string]any{}, nil).wantError(http.StatusForbidden, "self_review")
	bia.do(http.MethodGet, "/team-timesheets/"+uuid.NewString()+"/"+thisWeek, nil, nil).wantError(http.StatusNotFound, "not_found")
	bia.do(http.MethodGet, teamPath(ana, "2026-12-01", ""), nil, nil).wantError(http.StatusBadRequest, "invalid_request")

	detail := bia.do(http.MethodGet, teamPath(ana, thisWeek, ""), nil, nil).want(http.StatusOK).sheet()
	if len(detail.Entries) != 2 || detail.Entries[0].JiraIssue == nil {
		t.Fatalf("detalhe para o gestor: %+v", detail)
	}

	// Devolver exige comentário; a semana volta a rascunho para a pessoa corrigir.
	bia.do(http.MethodPost, teamPath(ana, thisWeek, "return"), map[string]any{"comment": "  "}, nil).
		wantError(http.StatusBadRequest, "comment_required")
	got = bia.do(http.MethodPost, teamPath(ana, thisWeek, "return"), map[string]any{"comment": "Faltou a quinta"}, nil).
		want(http.StatusOK).sheet()
	if got.Status != api.TimesheetReturned || got.Comment != "Faltou a quinta" || got.DecidedBy == nil || got.DecidedBy.Id != bia.me.Id {
		t.Fatalf("devolução: %+v", got)
	}
	bia.do(http.MethodPost, teamPath(ana, thisWeek, "approve"), map[string]any{}, nil).wantError(http.StatusConflict, "not_submitted")
	ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(18, 0), at(19, 0)), nil).want(http.StatusCreated)

	// Reenvio e aprovação: os blocos ficam aprovados e travados.
	ana.do(http.MethodPost, "/timesheets/"+thisWeek+"/submit", nil, nil).want(http.StatusOK)
	got = bia.do(http.MethodPost, teamPath(ana, thisWeek, "approve"), map[string]any{"comment": "ok"}, nil).want(http.StatusOK).sheet()
	if got.Status != api.TimesheetApproved || got.TotalMin != 210 || got.DecidedAt == nil {
		t.Fatalf("aprovação: %+v", got)
	}
	for _, e := range got.Entries {
		if e.Status != api.Approved {
			t.Fatalf("bloco %s com status %s depois da aprovação", e.Id, e.Status)
		}
	}
	ana.do(http.MethodDelete, "/time-entries/"+e1.Id.String(), nil, nil).wantError(http.StatusConflict, "locked")
	ana.do(http.MethodPost, "/timesheets/"+thisWeek+"/submit", nil, nil).wantError(http.StatusConflict, "already_approved")
	ana.do(http.MethodPost, "/timesheets/"+thisWeek+"/withdraw", nil, nil).wantError(http.StatusConflict, "already_approved")
	bia.do(http.MethodPost, teamPath(ana, thisWeek, "approve"), map[string]any{}, nil).wantError(http.StatusConflict, "already_approved")
	bia.do(http.MethodPost, teamPath(ana, thisWeek, "return"), map[string]any{"comment": "ops"}, nil).
		wantError(http.StatusConflict, "already_approved")

	// Só admin devolve semana aprovada.
	a.exec("UPDATE users SET role = 'admin' WHERE id = $1", caio.me.Id)
	got = caio.do(http.MethodPost, teamPath(ana, thisWeek, "return"), map[string]any{"comment": "Correção do cliente"}, nil).
		want(http.StatusOK).sheet()
	if got.Status != api.TimesheetReturned {
		t.Fatalf("admin devolvendo semana aprovada: %+v", got)
	}
	caio.do(http.MethodGet, "/team-timesheets?weekStart="+thisWeek, nil, nil).want(http.StatusOK).decode(&list)
	if len(list.Items) != 2 {
		t.Fatalf("admin vê a organização toda (menos ele): %+v", list.Items)
	}

	// Cada mudança de situação vai para a auditoria.
	var n int
	if err := a.pool.QueryRow(context.Background(),
		"SELECT count(*) FROM audit_log WHERE entity = 'timesheet'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 5 {
		t.Fatalf("auditoria com %d registros de semana, esperava 5", n)
	}
}

func TestTimesheetWithdrawAndTimer(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.test")
	s := a.seed(ana.me.Organization.Id)

	ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(12, 0), at(13, 0)), nil).want(http.StatusCreated)
	ana.do(http.MethodPost, "/timesheets/"+thisWeek+"/withdraw", nil, nil).wantError(http.StatusConflict, "not_submitted")
	ana.do(http.MethodPost, "/timesheets/"+thisWeek+"/submit", nil, nil).want(http.StatusOK)
	got := ana.do(http.MethodPost, "/timesheets/"+thisWeek+"/withdraw", nil, nil).want(http.StatusOK).sheet()
	if got.Status != api.TimesheetDraft || got.Entries[0].Status != api.Draft {
		t.Fatalf("cancelar envio: %+v", got)
	}
	ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(14, 0), at(15, 0)), nil).want(http.StatusCreated)
	ana.do(http.MethodPost, "/timesheets/2026-12-02/withdraw", nil, nil).wantError(http.StatusBadRequest, "invalid_request")
	ana.do(http.MethodPost, "/timesheets/2026-12-02/submit", nil, nil).wantError(http.StatusBadRequest, "invalid_request")

	// Timer rodando na semana impede o envio.
	a.exec(`INSERT INTO time_entries (organization_id, user_id, jira_issue_id, started_at, source)
	        VALUES ($1, $2, '10001', $3, 'timer')`, ana.me.Organization.Id, ana.me.Id, at(20, 0))
	ana.do(http.MethodPost, "/timesheets/"+thisWeek+"/submit", nil, nil).wantError(http.StatusConflict, "timer_running")
}

func TestClosedPeriod(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.test")
	adm := a.login("adm@empresa.test")
	a.exec("UPDATE users SET role = CASE WHEN id = $1 THEN 'admin' ELSE 'member' END", adm.me.Id)
	s := a.seed(ana.me.Organization.Id)

	e := ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(12, 0), at(13, 0)), nil).want(http.StatusCreated).entry()

	var cp api.ClosedPeriod
	ana.do(http.MethodGet, "/closed-period", nil, nil).want(http.StatusOK).decode(&cp)
	if cp.ClosedThrough != nil {
		t.Fatalf("período fechado inicial: %v", cp.ClosedThrough)
	}
	ana.do(http.MethodPut, "/closed-period", map[string]any{"closedThrough": "2026-11-30"}, nil).wantError(http.StatusForbidden, "forbidden")
	adm.do(http.MethodPut, "/closed-period", map[string]any{"closedThrough": "2026-12-01"}, nil).want(http.StatusOK).decode(&cp)
	if cp.ClosedThrough == nil || cp.ClosedThrough.String() != "2026-12-01" {
		t.Fatalf("período fechado: %v", cp.ClosedThrough)
	}

	// Até 1º/12 (no fuso da pessoa) está fechado; dia 2 segue aberto.
	ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(15, 0), at(16, 0)), nil).wantError(http.StatusConflict, "period_closed")
	ana.do(http.MethodDelete, "/time-entries/"+e.Id.String(), nil, nil).wantError(http.StatusConflict, "period_closed")
	ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(12, 0).AddDate(0, 0, 1), at(13, 0).AddDate(0, 0, 1)), nil).
		want(http.StatusCreated)
	// 23:30 de 1º/12 em São Paulo já é dia 2 em UTC, mas ainda é período fechado.
	ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(2, 0).AddDate(0, 0, 1), at(2, 30).AddDate(0, 0, 1)), nil).
		wantError(http.StatusConflict, "period_closed")

	// Enviar e aprovar só mudam status, então ainda funcionam no período fechado.
	ana.do(http.MethodPost, "/timesheets/"+thisWeek+"/submit", nil, nil).want(http.StatusOK)

	adm.do(http.MethodPut, "/closed-period", map[string]any{"closedThrough": nil}, nil).want(http.StatusOK).decode(&cp)
	if cp.ClosedThrough != nil {
		t.Fatalf("reabrir: %v", cp.ClosedThrough)
	}
	ana.do(http.MethodPost, "/timesheets/"+thisWeek+"/withdraw", nil, nil).want(http.StatusOK)
	ana.do(http.MethodDelete, "/time-entries/"+e.Id.String(), nil, nil).want(http.StatusNoContent)
}

func TestTimerInLockedWeek(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.test")
	s := a.seed(ana.me.Organization.Id)
	week := mondayOfNow(t, a)
	// Um bloco hoje para a semana atual poder ser enviada.
	a.exec(`INSERT INTO time_entries (organization_id, user_id, jira_issue_id, started_at, ended_at)
	        VALUES ($1, $2, '10001', now() - interval '2 hours', now() - interval '1 hour')`, ana.me.Organization.Id, ana.me.Id)
	ana.do(http.MethodPost, "/timesheets/"+week+"/submit", nil, nil).want(http.StatusOK)
	ana.do(http.MethodPost, "/timer/start", map[string]any{"jiraIssueKey": s.issueKey}, nil).wantError(http.StatusConflict, "locked")
}

// mondayOfNow é a segunda-feira da semana atual no fuso da pessoa (o do banco).
func mondayOfNow(t *testing.T, a *app) string {
	t.Helper()
	var d string
	if err := a.pool.QueryRow(context.Background(),
		`SELECT to_char(date_trunc('week', now() AT TIME ZONE 'America/Sao_Paulo'), 'YYYY-MM-DD')`).Scan(&d); err != nil {
		t.Fatal(err)
	}
	return d
}
