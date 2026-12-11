package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alveshm/timetrack/backend/internal/api"
	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/jira"
)

// jiraCreator imita o serviço do Jira na criação: grava a issue na cópia
// local da organização, como o serviço de verdade faz.
type jiraCreator struct {
	api.JiraIntegration
	pool *pgxpool.Pool
	n    int
}

func (j *jiraCreator) CreatableProjects(context.Context, auth.Principal, string) ([]jira.Project, error) {
	return []jira.Project{{ID: "10100", Key: "NOVO", Name: "Novo", IssueTypes: []jira.IssueType{{ID: "1", Name: "Tarefa"}}}}, nil
}

func (j *jiraCreator) CreateIssue(ctx context.Context, p auth.Principal, n jira.NewIssue) (jira.Created, error) {
	if n.ProjectKey == "CLI" {
		return jira.Created{}, &jira.MissingFieldsError{Fields: []string{"Cliente"}, CreateURL: "https://empresa.atlassian.net/secure/CreateIssueDetails!init.jspa?pid=1"}
	}
	j.n++
	is := jira.Issue{
		ID: "9000" + string(rune('0'+j.n)), Key: n.ProjectKey + "-" + string(rune('0'+j.n)), Summary: n.Summary,
		ProjectKey: n.ProjectKey, ProjectName: "Novo", IssueType: "Tarefa", StatusCategory: "new", Status: "A fazer",
		URL: "https://empresa.atlassian.net/browse/" + n.ProjectKey,
	}
	if _, err := db.New(j.pool).UpsertJiraIssue(ctx, db.UpsertJiraIssueParams{
		OrganizationID: p.OrganizationID, JiraIssueID: is.ID, Key: is.Key, Summary: is.Summary,
		ProjectKey: is.ProjectKey, ProjectName: is.ProjectName, IssueType: is.IssueType, StatusCategory: "new",
		UpdatedAt: time.Now(),
	}); err != nil {
		return jira.Created{}, err
	}
	return jira.Created{Issue: is, Assigned: n.AssignToMe}, nil
}

func TestCreateJiraIssueAndStartTimer(t *testing.T) {
	j := &jiraCreator{}
	a := newAppWithJira(t, j)
	j.pool = a.pool
	ana := a.login("ana@empresa.com")
	bia := a.login("bia@empresa.com")
	a.clock.Set(at(9, 0))

	var projects api.JiraProjectList
	ana.do(http.MethodGet, "/jira/projects", nil, nil).want(http.StatusOK).decode(&projects)
	if len(projects.Projects) != 1 || projects.Projects[0].IssueTypes[0].Id != "1" {
		t.Fatalf("%+v", projects)
	}

	// Cria e já dá play na issue nova.
	var created api.JiraIssueCreated
	ana.do(http.MethodPost, "/jira/issues", map[string]any{
		"projectKey": "NOVO", "issueTypeId": "1", "summary": "Preparar apresentação", "startTimer": true,
	}, nil).want(http.StatusCreated).decode(&created)
	if created.Issue.Key != "NOVO-1" || !created.Assigned || created.TimerError != nil || created.Timer == nil {
		t.Fatalf("%s", mustJSON(created))
	}
	wantStatus(t, *created.Timer, api.Running, "NOVO-1", 0)
	wantStatus(t, ana.timer(), api.Running, "NOVO-1", 0)

	// Cria outra com o timer rodando: o play troca de issue (pausa a anterior).
	a.clock.Advance(15 * time.Minute)
	ana.do(http.MethodPost, "/jira/issues", map[string]any{
		"projectKey": "NOVO", "issueTypeId": "1", "summary": "Outra", "startTimer": true, "assignToMe": false,
	}, nil).want(http.StatusCreated).decode(&created)
	if created.Assigned || created.Timer == nil {
		t.Fatalf("%s", mustJSON(created))
	}
	wantStatus(t, *created.Timer, api.Running, "NOVO-2", 0)
	if list := ana.entries(); len(list) != 2 || list[0].JiraIssue.Key != "NOVO-1" || list[0].EndedAt == nil {
		t.Fatalf("lançamentos: %s", mustJSON(list))
	}

	// Sem startTimer, o timer da pessoa não muda; o de outra pessoa nunca muda.
	created = api.JiraIssueCreated{}
	ana.do(http.MethodPost, "/jira/issues", map[string]any{
		"projectKey": "NOVO", "issueTypeId": "1", "summary": "Sem timer",
	}, nil).want(http.StatusCreated).decode(&created)
	if created.Timer != nil {
		t.Fatalf("%s", mustJSON(created))
	}
	wantStatus(t, ana.timer(), api.Running, "NOVO-2", 0)
	wantStatus(t, bia.timer(), api.Idle, "", 0)

	// Campo obrigatório que o formulário não tem: 422 com o link do Jira.
	r := ana.do(http.MethodPost, "/jira/issues", map[string]any{
		"projectKey": "CLI", "issueTypeId": "1", "summary": "Proposta",
	}, nil).wantError(http.StatusUnprocessableEntity, "jira_required_fields")
	if !strings.Contains(string(r.body), "CreateIssueDetails") {
		t.Errorf("%s", r.body)
	}

	// Resumo vazio não chega ao Jira.
	before := j.n
	ana.do(http.MethodPost, "/jira/issues", map[string]any{"projectKey": "NOVO", "issueTypeId": "1", "summary": " "}, nil).
		wantError(http.StatusBadRequest, "invalid_request")
	if j.n != before {
		t.Error("chamou o Jira com resumo vazio")
	}
}

func TestCreateJiraIssueTimerOverlap(t *testing.T) {
	j := &jiraCreator{}
	a := newAppWithJira(t, j)
	j.pool = a.pool
	ana := a.login("ana@empresa.com")
	s := a.seed(ana.me.Organization.Id)

	// Um bloco que vai até mais tarde impede o play; a issue é criada assim mesmo.
	a.clock.Set(at(9, 0))
	ana.do(http.MethodPost, "/time-entries", map[string]any{
		"jiraIssueKey": s.issueKey, "startedAt": at(8, 0), "endedAt": at(11, 0),
	}, nil).want(http.StatusCreated)
	var created api.JiraIssueCreated
	ana.do(http.MethodPost, "/jira/issues", map[string]any{
		"projectKey": "NOVO", "issueTypeId": "1", "summary": "Durante a reunião", "startTimer": true,
	}, nil).want(http.StatusCreated).decode(&created)
	if created.Timer != nil || created.TimerError == nil || created.TimerError.Code != "overlap" || created.Issue.Key != "NOVO-1" {
		t.Fatalf("%s", mustJSON(created))
	}
	wantStatus(t, ana.timer(), api.Idle, "", 0)
}
