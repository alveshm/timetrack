package api

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/jira"
)

// fakeCreator responde a criação de issues sem chamar o Jira.
type fakeCreator struct {
	JiraIntegration
	gotQ     string
	got      *jira.NewIssue
	projects []jira.Project
	created  jira.Created
	err      error
}

func (f *fakeCreator) CreatableProjects(_ context.Context, _ auth.Principal, q string) ([]jira.Project, error) {
	f.gotQ = q
	return f.projects, f.err
}

func (f *fakeCreator) CreateIssue(_ context.Context, _ auth.Principal, n jira.NewIssue) (jira.Created, error) {
	f.got = &n
	return f.created, f.err
}

func TestListJiraProjects(t *testing.T) {
	ctx := auth.WithPrincipal(context.Background(), auth.Principal{UserID: uuid.New(), OrganizationID: uuid.New()})

	if res, _ := NewServer(nil, nil, false).ListJiraProjects(context.Background(), ListJiraProjectsRequestObject{}); res == nil {
		t.Fatal("sem resposta")
	} else if _, ok := res.(ListJiraProjects401JSONResponse); !ok {
		t.Errorf("sem sessão: %T", res)
	}
	if res, _ := NewServer(nil, nil, false).ListJiraProjects(ctx, ListJiraProjectsRequestObject{}); res.(ListJiraProjects409JSONResponse).Code != "jira_not_configured" {
		t.Errorf("sem integração: %#v", res)
	}

	f := &fakeCreator{projects: []jira.Project{{ID: "1", Key: "PROJ", Name: "Projeto", IssueTypes: []jira.IssueType{{ID: "10", Name: "Tarefa"}}}}}
	res, err := NewServer(nil, nil, false).WithJira(f).ListJiraProjects(ctx, ListJiraProjectsRequestObject{Params: ListJiraProjectsParams{Q: ptr("proj")}})
	if err != nil {
		t.Fatal(err)
	}
	body := res.(ListJiraProjects200JSONResponse)
	if f.gotQ != "proj" || len(body.Projects) != 1 || body.Projects[0].Key != "PROJ" || body.Projects[0].IssueTypes[0].Name != "Tarefa" {
		t.Errorf("%+v", body)
	}

	res, _ = NewServer(nil, nil, false).WithJira(&fakeCreator{err: jira.ErrNotConnected}).ListJiraProjects(ctx, ListJiraProjectsRequestObject{})
	if r, ok := res.(ListJiraProjects409JSONResponse); !ok || r.Code != "jira_not_connected" {
		t.Errorf("%#v", res)
	}
	res, _ = NewServer(nil, nil, false).WithJira(&fakeCreator{err: errors.New("rede")}).ListJiraProjects(ctx, ListJiraProjectsRequestObject{})
	if r, ok := res.(ListJiraProjects502JSONResponse); !ok || r.Code != "jira_unavailable" || strings.Contains(r.Message, "rede") {
		t.Errorf("%#v", res)
	}
}

func TestCreateJiraIssueValidationAndErrors(t *testing.T) {
	ctx := auth.WithPrincipal(context.Background(), auth.Principal{UserID: uuid.New(), OrganizationID: uuid.New()})
	call := func(f JiraIntegration, body JiraIssueCreate) CreateJiraIssueResponseObject {
		t.Helper()
		s := NewServer(nil, nil, false)
		if f != nil {
			s.WithJira(f)
		}
		res, err := s.CreateJiraIssue(ctx, CreateJiraIssueRequestObject{Body: &body})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	ok := JiraIssueCreate{ProjectKey: "PROJ", IssueTypeId: "10", Summary: "Resumo"}

	// Validação antes de chamar o Jira.
	for _, b := range []JiraIssueCreate{
		{IssueTypeId: "10", Summary: "x"},
		{ProjectKey: "PROJ", Summary: "x"},
		{ProjectKey: "PROJ", IssueTypeId: "10", Summary: "   "},
		{ProjectKey: "PROJ", IssueTypeId: "10", Summary: "duas\nlinhas"},
		{ProjectKey: "PROJ", IssueTypeId: "10", Summary: strings.Repeat("é", 256)},
		{ProjectKey: "PROJ", IssueTypeId: "10", Summary: "x", Description: ptr(strings.Repeat("a", 10001))},
	} {
		f := &fakeCreator{}
		if _, isBad := call(f, b).(CreateJiraIssue400JSONResponse); !isBad || f.got != nil {
			t.Errorf("%+v passou", b)
		}
	}

	// Padrões: atribuir a mim ligado; espaços nas pontas saem.
	f := &fakeCreator{created: jira.Created{Issue: jira.Issue{ID: "1", Key: "PROJ-1", StatusCategory: "new"}, Assigned: true}}
	res := call(f, JiraIssueCreate{ProjectKey: " PROJ ", IssueTypeId: "10", Summary: " Resumo ", Description: ptr("d")})
	if r, isOK := res.(CreateJiraIssue201JSONResponse); !isOK || r.Issue.Key != "PROJ-1" || !r.Assigned || r.Timer != nil {
		t.Fatalf("%#v", res)
	}
	if *f.got != (jira.NewIssue{ProjectKey: "PROJ", IssueTypeID: "10", Summary: "Resumo", Description: "d", AssignToMe: true}) {
		t.Errorf("mandou %+v", *f.got)
	}
	call(f, JiraIssueCreate{ProjectKey: "PROJ", IssueTypeId: "10", Summary: "x", AssignToMe: ptr(false)})
	if f.got.AssignToMe {
		t.Error("assignToMe false foi ignorado")
	}

	// Play pedido sem timer ligado no servidor: cria e conta o motivo.
	res = call(f, JiraIssueCreate{ProjectKey: "PROJ", IssueTypeId: "10", Summary: "x", StartTimer: ptr(true)})
	if r := res.(CreateJiraIssue201JSONResponse); r.TimerError == nil || r.TimerError.Code != "timer_unavailable" {
		t.Errorf("%#v", r)
	}

	if r, isConflict := call(nil, ok).(CreateJiraIssue409JSONResponse); !isConflict || r.Code != "jira_not_configured" {
		t.Errorf("sem integração: %#v", r)
	}

	for _, c := range []struct {
		err  error
		code string
	}{
		{&jira.MissingFieldsError{Fields: []string{"Cliente"}, CreateURL: "https://empresa.atlassian.net/secure/CreateIssueDetails!init.jspa?pid=1"}, "jira_required_fields"},
		{&jira.RejectedError{Messages: []string{"summary: muito longo"}}, "jira_rejected"},
		{jira.ErrProjectNotFound, "jira_project_unknown"},
		{jira.ErrNotConnected, "jira_not_connected"},
		{errors.Join(jira.ErrNeedsReauth, errors.New("x")), "jira_needs_reauth"},
		{&jira.APIError{StatusCode: 500}, "jira_unavailable"},
	} {
		var code string
		switch r := call(&fakeCreator{err: c.err}, ok).(type) {
		case CreateJiraIssue422JSONResponse:
			code = r.Code
			if c.code == "jira_required_fields" && (r.CreateUrl == nil || (*r.Fields)[0] != "Cliente") {
				t.Errorf("sem link ou campos: %#v", r)
			}
			if c.code == "jira_rejected" && (r.JiraMessages == nil || (*r.JiraMessages)[0] != "summary: muito longo") {
				t.Errorf("sem mensagens do Jira: %#v", r)
			}
		case CreateJiraIssue409JSONResponse:
			code = r.Code
		case CreateJiraIssue502JSONResponse:
			code = r.Code
		}
		if code != c.code {
			t.Errorf("%v: %q, esperava %q", c.err, code, c.code)
		}
	}
}
