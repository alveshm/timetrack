package api_test

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alveshm/timetrack/backend/internal/api"
	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/jira"
)

// jiraLookup imita o jira.Service.LookupIssue: conhece algumas chaves no
// "Jira" e grava na cópia local as que acha, como o serviço de verdade.
type jiraLookup struct {
	api.JiraIntegration
	pool  *pgxpool.Pool
	known map[string]string // chave → resumo
	mu    sync.Mutex
	asked []string
}

func (j *jiraLookup) LookupIssue(ctx context.Context, p auth.Principal, key string) (jira.Issue, error) {
	j.mu.Lock()
	j.asked = append(j.asked, key)
	j.mu.Unlock()
	summary, ok := j.known[key]
	if !ok {
		return jira.Issue{}, jira.ErrIssueNotFound
	}
	is := jira.Issue{ID: "77" + key[len(key)-1:], Key: key, Summary: summary, ProjectKey: "OPS", ProjectName: "Operações",
		IssueType: "Tarefa", StatusCategory: "new"}
	_, err := db.New(j.pool).UpsertJiraIssue(ctx, db.UpsertJiraIssueParams{
		OrganizationID: p.OrganizationID, JiraIssueID: is.ID, Key: is.Key, Summary: is.Summary,
		ProjectKey: is.ProjectKey, ProjectName: is.ProjectName, IssueType: is.IssueType, StatusCategory: is.StatusCategory,
		UpdatedAt: time.Now(),
	})
	return is, err
}

func (j *jiraLookup) calls() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]string(nil), j.asked...)
}

// Uma chave digitada à mão (fora do seletor) é buscada no Jira antes de
// gravar o lançamento, no lançamento, no lote, na troca de issue e no timer.
func TestTypedIssueKeyIsFetchedFromJira(t *testing.T) {
	j := &jiraLookup{known: map[string]string{"OPS-7": "Migrar o banco", "OPS-8": "Backup", "OPS-9": "Monitoração"}}
	a := newAppWithJira(t, j)
	j.pool = a.pool
	ana := a.login("ana@empresa.com")
	s := a.seed(ana.me.Organization.Id)
	a.clock.Set(at(18, 0))

	// Lançamento com a chave em minúsculas: busca OPS-7 e grava o bloco.
	e := ana.do(http.MethodPost, "/time-entries", newEntry("ops-7", at(9, 0), at(10, 0)), nil).
		want(http.StatusCreated).entry()
	if e.JiraIssue == nil || e.JiraIssue.Key != "OPS-7" || e.JiraIssue.Summary != "Migrar o banco" {
		t.Fatalf("%s", mustJSON(e))
	}

	// Chave que já está na cópia local não chama o Jira.
	ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(10, 0), at(11, 0)), nil).want(http.StatusCreated)
	if got := j.calls(); len(got) != 1 {
		t.Fatalf("chamadas ao Jira: %v", got)
	}

	// Chave que nem o Jira conhece continua dando jira_issue_unknown.
	ana.do(http.MethodPost, "/time-entries", newEntry("OPS-404", at(11, 0), at(12, 0)), nil).
		wantError(http.StatusUnprocessableEntity, "jira_issue_unknown")

	// No lote, cada chave nova é buscada uma vez.
	ana.do(http.MethodPost, "/time-entries/bulk", map[string]any{"items": []any{
		newEntry("OPS-8", at(12, 0), at(13, 0)),
		newEntry("OPS-8", at(13, 0), at(14, 0)),
	}}, nil).want(http.StatusCreated)

	// Trocar a issue de um bloco por uma chave nova.
	var changed api.TimeEntry
	ana.do(http.MethodPatch, "/time-entries/"+e.Id.String(), map[string]any{"jiraIssueKey": "OPS-9"},
		map[string]string{"If-Match": fmt.Sprintf(`"%d"`, e.Version)}).want(http.StatusOK).decode(&changed)
	if changed.JiraIssue == nil || changed.JiraIssue.Key != "OPS-9" {
		t.Fatalf("%s", mustJSON(changed))
	}

	want := []string{"OPS-7", "OPS-404", "OPS-8", "OPS-9"}
	if got := j.calls(); len(got) != len(want) {
		t.Fatalf("chamadas ao Jira: %v, quero %v", got, want)
	} else {
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("chamadas ao Jira: %v, quero %v", got, want)
			}
		}
	}
}

func TestTypedIssueKeyStartsTimer(t *testing.T) {
	j := &jiraLookup{known: map[string]string{"OPS-7": "Migrar o banco"}}
	a := newAppWithJira(t, j)
	j.pool = a.pool
	ana := a.login("ana@empresa.com")
	a.clock.Set(at(9, 0))

	var st api.TimerState
	ana.do(http.MethodPost, "/timer/start", map[string]any{"jiraIssueKey": "OPS-7"}, nil).want(http.StatusOK).decode(&st)
	wantStatus(t, st, api.Running, "OPS-7", 0)
}
