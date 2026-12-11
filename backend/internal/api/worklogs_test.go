package api_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/alveshm/timetrack/backend/internal/api"
)

// O envio em si é do worker (testado em internal/jira); aqui o teste faz o
// papel dele direto no banco e confere o que a API mostra.
func TestJiraWorklogStatusAndRetry(t *testing.T) {
	a := newApp(t)
	ana, bia := a.login("ana@empresa.com"), a.login("bia@empresa.com")
	s := a.seed(ana.me.Organization.Id)
	ctx := context.Background()

	e := ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(9, 0), at(10, 0)), nil).want(http.StatusCreated).entry()
	if e.JiraSync == nil || e.JiraSync.Status != api.Pending || e.JiraSync.ErrorCode != nil {
		t.Fatalf("bloco novo: jiraSync = %+v, quer pending", e.JiraSync)
	}
	act := ana.do(http.MethodPost, "/time-entries",
		map[string]any{"activityId": s.activity, "startedAt": at(10, 0), "endedAt": at(11, 0)}, nil).want(http.StatusCreated).entry()
	if act.JiraSync != nil {
		t.Fatalf("atividade interna com jiraSync: %+v", act.JiraSync)
	}

	// O worker não conseguiu: a Ana não conectou o Jira.
	if _, err := a.pool.Exec(ctx, `UPDATE external_links SET sync_status = 'failed', error_code = 'not_connected',
		last_error = 'conecte o Jira para enviar as horas' WHERE time_entry_id = $1`, e.Id); err != nil {
		t.Fatal(err)
	}
	path := "/time-entries/" + e.Id.String()
	got := ana.do(http.MethodGet, path, nil, nil).want(http.StatusOK).entry()
	if got.JiraSync == nil || got.JiraSync.Status != api.Failed || got.JiraSync.ErrorCode == nil ||
		*got.JiraSync.ErrorCode != "not_connected" || got.JiraSync.Error == nil {
		t.Fatalf("depois da falha: %+v", got.JiraSync)
	}

	var sum api.JiraWorklogSummary
	ana.do(http.MethodGet, "/integrations/jira/worklogs", nil, nil).want(http.StatusOK).decode(&sum)
	if sum.Failed != 1 || sum.Pending != 0 || len(sum.FailedItems) != 1 {
		t.Fatalf("resumo: %+v", sum)
	}
	f := sum.FailedItems[0]
	if f.EntryId != e.Id || f.JiraIssue == nil || f.JiraIssue.Key != s.issueKey || f.JiraIssue.ProjectKey != "PROJ" ||
		f.DurationMin != 60 || f.Deleted || f.ErrorCode != "not_connected" {
		t.Fatalf("item parado: %+v", f)
	}
	// Cada um vê só os próprios envios.
	var other api.JiraWorklogSummary
	bia.do(http.MethodGet, "/integrations/jira/worklogs", nil, nil).want(http.StatusOK).decode(&other)
	if other.Failed != 0 || other.Pending != 0 || len(other.FailedItems) != 0 {
		t.Fatalf("a Bia viu envios da Ana: %+v", other)
	}

	// Reenviar põe na fila de novo; só a dona do bloco pode.
	bia.do(http.MethodPost, path+"/jira-sync", nil, nil).wantError(http.StatusNotFound, "not_found")
	var sync api.JiraWorklogSync
	ana.do(http.MethodPost, path+"/jira-sync", nil, nil).want(http.StatusAccepted).decode(&sync)
	if sync.Status != api.Pending {
		t.Fatalf("reenvio: %+v", sync)
	}
	if got := ana.do(http.MethodGet, path, nil, nil).want(http.StatusOK).entry(); got.JiraSync.Status != api.Pending || got.JiraSync.ErrorCode != nil {
		t.Fatalf("depois de reenviar: %+v", got.JiraSync)
	}
	// Bloco de atividade não tem o que reenviar.
	ana.do(http.MethodPost, "/time-entries/"+act.Id.String()+"/jira-sync", nil, nil).wantError(http.StatusNotFound, "not_found")

	// Apagar um bloco enviado deixa o envio pendente (para tirar do Jira).
	if _, err := a.pool.Exec(ctx, `UPDATE external_links SET sync_status = 'synced', external_id = '20001',
		external_parent_id = '10001' WHERE time_entry_id = $1`, e.Id); err != nil {
		t.Fatal(err)
	}
	cur := ana.do(http.MethodGet, path, nil, nil).want(http.StatusOK)
	if cur.entry().JiraSync.Status != api.Synced {
		t.Fatal("esperava synced")
	}
	ana.do(http.MethodDelete, path, nil, map[string]string{"If-Match": cur.header.Get("ETag")}).want(http.StatusNoContent)
	var status string
	if err := a.pool.QueryRow(ctx, `SELECT sync_status FROM external_links WHERE time_entry_id = $1`, e.Id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "pending" {
		t.Fatalf("apagar deixou o envio %q", status)
	}
}
