package api

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/jira"
)

// fakePicker responde o seletor sem chamar o Jira.
type fakePicker struct {
	JiraIntegration
	gotP     auth.Principal
	gotQ     string
	gotLimit int
	res      jira.PickerResult
	err      error
}

func (f *fakePicker) Picker(_ context.Context, p auth.Principal, q string, limit int) (jira.PickerResult, error) {
	f.gotP, f.gotQ, f.gotLimit = p, q, limit
	return f.res, f.err
}

func ptr[T any](v T) *T { return &v }

func TestPickJiraIssues(t *testing.T) {
	p := auth.Principal{UserID: uuid.New(), OrganizationID: uuid.New(), Role: auth.RoleMember}
	ctx := auth.WithPrincipal(context.Background(), p)

	t.Run("sem sessão", func(t *testing.T) {
		res, err := NewServer(nil, nil, false).WithJira(&fakePicker{}).PickJiraIssues(context.Background(), PickJiraIssuesRequestObject{})
		if _, ok := res.(PickJiraIssues401JSONResponse); !ok || err != nil {
			t.Fatalf("%T %v", res, err)
		}
	})

	t.Run("sem integração", func(t *testing.T) {
		res, _ := NewServer(nil, nil, false).PickJiraIssues(ctx, PickJiraIssuesRequestObject{})
		if r, ok := res.(PickJiraIssues409JSONResponse); !ok || r.Code != "jira_not_configured" {
			t.Fatalf("%#v", res)
		}
	})

	t.Run("resultado", func(t *testing.T) {
		f := &fakePicker{res: jira.PickerResult{
			Query: "PROJ-1", Match: jira.MatchKey,
			Recent: []jira.Issue{}, Assigned: []jira.Issue{},
			Results: []jira.Issue{{
				ID: "10000", Key: "PROJ-1", Summary: "Relatório", ProjectKey: "PROJ", ProjectName: "Projeto",
				IssueType: "Tarefa", StatusCategory: "indeterminate", Status: "Em andamento",
				ParentKey: "PROJ-0", URL: "https://empresa.atlassian.net/browse/PROJ-1",
			}},
		}}
		res, err := NewServer(nil, nil, false).WithJira(f).PickJiraIssues(ctx, PickJiraIssuesRequestObject{
			Params: PickJiraIssuesParams{Q: ptr("PROJ-1"), Limit: ptr(500)},
		})
		if err != nil {
			t.Fatal(err)
		}
		body, ok := res.(PickJiraIssues200JSONResponse)
		if !ok {
			t.Fatalf("%#v", res)
		}
		if f.gotP != p || f.gotQ != "PROJ-1" || f.gotLimit != 50 {
			t.Errorf("chamou com %+v %q %d", f.gotP, f.gotQ, f.gotLimit)
		}
		if *body.Query != "PROJ-1" || *body.Match != Key || len(body.Results) != 1 || body.Recent == nil || body.Assigned == nil {
			t.Errorf("%+v", body)
		}
		got := body.Results[0]
		if got.Key != "PROJ-1" || *got.Status != "Em andamento" || *got.ParentKey != "PROJ-0" || got.StatusCategory != Indeterminate || got.Url == "" {
			t.Errorf("%+v", got)
		}
	})

	t.Run("sem texto não manda query nem match", func(t *testing.T) {
		f := &fakePicker{res: jira.PickerResult{Recent: []jira.Issue{}, Assigned: []jira.Issue{}, Results: []jira.Issue{}}}
		res, _ := NewServer(nil, nil, false).WithJira(f).PickJiraIssues(ctx, PickJiraIssuesRequestObject{})
		body := res.(PickJiraIssues200JSONResponse)
		if body.Query != nil || body.Match != nil || f.gotLimit != 10 {
			t.Errorf("%+v limit=%d", body, f.gotLimit)
		}
	})

	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{jira.ErrNotConfigured, 409, "jira_not_configured"},
		{jira.ErrNotConnected, 409, "jira_not_connected"},
		{fmt.Errorf("x: %w", jira.ErrNeedsReauth), 409, "jira_needs_reauth"},
		{jira.ErrOtherSite, 422, "jira_other_site"},
		{jira.ErrLinkUnknown, 422, "jira_link_unknown"},
		{&jira.APIError{StatusCode: 500}, 502, "jira_unavailable"},
		{errors.New("rede"), 502, "jira_unavailable"},
	} {
		res, err := NewServer(nil, nil, false).WithJira(&fakePicker{err: c.err}).PickJiraIssues(ctx, PickJiraIssuesRequestObject{})
		if err != nil {
			t.Fatal(err)
		}
		var code string
		var status int
		switch r := res.(type) {
		case PickJiraIssues409JSONResponse:
			code, status = r.Code, 409
		case PickJiraIssues422JSONResponse:
			code, status = r.Code, 422
		case PickJiraIssues502JSONResponse:
			code, status = r.Code, 502
			if r.Message != "o Jira não respondeu; tente de novo em instantes" {
				t.Errorf("502 vaza o erro: %s", r.Message)
			}
		}
		if status != c.status || code != c.code {
			t.Errorf("%v: %d %s (quer %d %s)", c.err, status, code, c.status, c.code)
		}
	}
}
