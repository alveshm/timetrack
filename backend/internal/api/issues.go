package api

import (
	"context"
	"errors"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/jira"
)

// PickJiraIssues monta o seletor de issues de um bloco (M08).
func (s *Server) PickJiraIssues(ctx context.Context, req PickJiraIssuesRequestObject) (PickJiraIssuesResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return PickJiraIssues401JSONResponse{unauthenticated()}, nil
	}
	if s.jira == nil {
		return PickJiraIssues409JSONResponse{Code: "jira_not_configured", Message: "a integração com o Jira não está configurada"}, nil
	}
	q := ""
	if req.Params.Q != nil {
		q = *req.Params.Q
	}
	limit := 10
	if req.Params.Limit != nil {
		limit = min(max(*req.Params.Limit, 1), 50)
	}
	if len(q) > 500 {
		q = q[:500]
	}

	res, err := s.jira.Picker(ctx, p, q, limit)
	switch {
	case errors.Is(err, jira.ErrNotConfigured):
		return PickJiraIssues409JSONResponse{Code: "jira_not_configured", Message: "a integração com o Jira não está configurada"}, nil
	case errors.Is(err, jira.ErrNotConnected):
		return PickJiraIssues409JSONResponse{Code: "jira_not_connected", Message: "conecte o Jira para escolher issues"}, nil
	case errors.Is(err, jira.ErrNeedsReauth):
		return PickJiraIssues409JSONResponse{Code: "jira_needs_reauth", Message: "conecte o Jira de novo para escolher issues"}, nil
	case errors.Is(err, jira.ErrOtherSite):
		return PickJiraIssues422JSONResponse{Code: "jira_other_site", Message: "o link é de outro site Jira"}, nil
	case errors.Is(err, jira.ErrLinkUnknown):
		return PickJiraIssues422JSONResponse{Code: "jira_link_unknown", Message: "o link não aponta para uma issue do Jira"}, nil
	case err != nil:
		msg := "o Jira não respondeu; tente de novo em instantes"
		if s.exposeErrors {
			msg = err.Error()
		}
		return PickJiraIssues502JSONResponse{Code: "jira_unavailable", Message: msg}, nil
	}

	body := JiraIssuePicker{
		Recent:   jiraIssues(res.Recent),
		Assigned: jiraIssues(res.Assigned),
		Results:  jiraIssues(res.Results),
	}
	if res.Query != "" {
		q := res.Query
		m := JiraIssuePickerMatch(res.Match)
		body.Query, body.Match = &q, &m
	}
	return PickJiraIssues200JSONResponse(body), nil
}

func jiraIssues(in []jira.Issue) []JiraIssue {
	out := make([]JiraIssue, 0, len(in))
	for _, is := range in {
		ji := JiraIssue{
			Id:             is.ID,
			Key:            is.Key,
			Summary:        is.Summary,
			ProjectKey:     is.ProjectKey,
			ProjectName:    is.ProjectName,
			IssueType:      is.IssueType,
			StatusCategory: JiraStatusCategory(is.StatusCategory),
			Url:            is.URL,
		}
		if is.Status != "" {
			st := is.Status
			ji.Status = &st
		}
		if is.ParentKey != "" {
			pk := is.ParentKey
			ji.ParentKey = &pk
		}
		out = append(out, ji)
	}
	return out
}
