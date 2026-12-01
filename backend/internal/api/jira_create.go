package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/jira"
	"github.com/alveshm/timetrack/backend/internal/timer"
)

// Criar issue no Jira pelo sistema (M12).

const (
	maxSummaryLength          = 255
	maxIssueDescriptionLength = 10000
)

// jiraNotReady traduz os erros de conexão com o Jira (409) e devolve ok=false
// quando o erro é outro.
func jiraNotReady(err error) (Error, bool) {
	switch {
	case errors.Is(err, jira.ErrNotConfigured):
		return Error{Code: "jira_not_configured", Message: "a integração com o Jira não está configurada"}, true
	case errors.Is(err, jira.ErrNotConnected):
		return Error{Code: "jira_not_connected", Message: "conecte o Jira para criar issues"}, true
	case errors.Is(err, jira.ErrNeedsReauth):
		return Error{Code: "jira_needs_reauth", Message: "conecte o Jira de novo para criar issues"}, true
	}
	return Error{}, false
}

func (s *Server) jiraUnavailable(err error) Error {
	msg := "o Jira não respondeu; tente de novo em instantes"
	if s.exposeErrors {
		msg = err.Error()
	}
	return Error{Code: "jira_unavailable", Message: msg}
}

// ListJiraProjects lista os projetos onde a pessoa pode criar issues.
func (s *Server) ListJiraProjects(ctx context.Context, req ListJiraProjectsRequestObject) (ListJiraProjectsResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return ListJiraProjects401JSONResponse{unauthenticated()}, nil
	}
	if s.jira == nil {
		e, _ := jiraNotReady(jira.ErrNotConfigured)
		return ListJiraProjects409JSONResponse(e), nil
	}
	q := ""
	if req.Params.Q != nil {
		q = *req.Params.Q
	}
	if len(q) > 200 {
		q = q[:200]
	}
	projects, err := s.jira.CreatableProjects(ctx, p, q)
	if err != nil {
		if e, ok := jiraNotReady(err); ok {
			return ListJiraProjects409JSONResponse(e), nil
		}
		return ListJiraProjects502JSONResponse(s.jiraUnavailable(err)), nil
	}
	out := JiraProjectList{Projects: make([]JiraProject, 0, len(projects))}
	for _, pr := range projects {
		jp := JiraProject{Id: pr.ID, Key: pr.Key, Name: pr.Name, IssueTypes: make([]JiraIssueType, 0, len(pr.IssueTypes))}
		for _, it := range pr.IssueTypes {
			jp.IssueTypes = append(jp.IssueTypes, JiraIssueType{Id: it.ID, Name: it.Name})
		}
		out.Projects = append(out.Projects, jp)
	}
	return ListJiraProjects200JSONResponse(out), nil
}

// CreateJiraIssue cria a issue com a conta da pessoa e, se pedido, dá play no
// timer nela.
func (s *Server) CreateJiraIssue(ctx context.Context, req CreateJiraIssueRequestObject) (CreateJiraIssueResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return CreateJiraIssue401JSONResponse{unauthenticated()}, nil
	}
	if req.Body == nil {
		return CreateJiraIssue400JSONResponse{BadRequestJSONResponse{Code: "invalid_request", Message: "corpo vazio"}}, nil
	}
	body := *req.Body
	n := jira.NewIssue{
		ProjectKey:  strings.TrimSpace(body.ProjectKey),
		IssueTypeID: strings.TrimSpace(body.IssueTypeId),
		Summary:     strings.TrimSpace(body.Summary),
		AssignToMe:  body.AssignToMe == nil || *body.AssignToMe,
	}
	if body.Description != nil {
		n.Description = *body.Description
	}
	if msg := validateNewIssue(n); msg != "" {
		return CreateJiraIssue400JSONResponse{BadRequestJSONResponse{Code: "invalid_request", Message: msg}}, nil
	}
	if s.jira == nil {
		e, _ := jiraNotReady(jira.ErrNotConfigured)
		return CreateJiraIssue409JSONResponse(e), nil
	}

	created, err := s.jira.CreateIssue(ctx, p, n)
	var missing *jira.MissingFieldsError
	var rejected *jira.RejectedError
	switch {
	case err == nil:
	case errors.As(err, &missing):
		fields, link := missing.Fields, missing.CreateURL
		return CreateJiraIssue422JSONResponse{
			Code:      "jira_required_fields",
			Message:   "esse projeto exige campos que só dá para preencher no Jira: " + strings.Join(fields, ", "),
			Fields:    &fields,
			CreateUrl: &link,
		}, nil
	case errors.As(err, &rejected):
		msgs := rejected.Messages
		return CreateJiraIssue422JSONResponse{
			Code:         "jira_rejected",
			Message:      "o Jira recusou a issue: " + strings.Join(msgs, "; "),
			JiraMessages: &msgs,
		}, nil
	case errors.Is(err, jira.ErrProjectNotFound):
		return CreateJiraIssue422JSONResponse{
			Code:    "jira_project_unknown",
			Message: "projeto ou tipo de issue não encontrado, ou você não pode criar issues nele",
		}, nil
	default:
		if e, ok := jiraNotReady(err); ok {
			return CreateJiraIssue409JSONResponse(e), nil
		}
		return CreateJiraIssue502JSONResponse(s.jiraUnavailable(err)), nil
	}

	out := JiraIssueCreated{Issue: jiraIssues([]jira.Issue{created.Issue})[0], Assigned: created.Assigned}
	if body.StartTimer != nil && *body.StartTimer {
		// A issue já existe no Jira: se o play falhar, a criação continua
		// valendo e a resposta conta o que houve com o timer.
		st, err := s.startTimerOn(ctx, p, created.Issue.ID)
		var e *entryError
		switch {
		case err == nil:
			out.Timer = &st
		case errors.As(err, &e):
			out.TimerError = &Error{Code: e.code, Message: e.msg}
		default:
			slog.ErrorContext(ctx, "dar play na issue criada", "err", err)
			out.TimerError = &Error{Code: "timer_failed", Message: "a issue foi criada, mas não deu para iniciar o timer; dê play nela"}
		}
	}
	return CreateJiraIssue201JSONResponse(out), nil
}

// startTimerOn dá play na issue (que já está na cópia local).
func (s *Server) startTimerOn(ctx context.Context, p auth.Principal, jiraIssueID string) (TimerState, error) {
	if s.entries == nil {
		return TimerState{}, newEntryError(http.StatusServiceUnavailable, "timer_unavailable", "o timer não está disponível")
	}
	var out TimerState
	err := s.timerTx(ctx, p, &out, func(q *db.Queries) (timer.Result, error) {
		return timer.Start(ctx, q, person(p), &timer.Target{JiraIssueID: &jiraIssueID}, nil, s.entries.now())
	})
	return out, err
}

func validateNewIssue(n jira.NewIssue) string {
	switch {
	case n.ProjectKey == "" || len(n.ProjectKey) > 50:
		return "escolha o projeto"
	case n.IssueTypeID == "" || len(n.IssueTypeID) > 50:
		return "escolha o tipo da issue"
	case n.Summary == "":
		return "escreva o resumo da issue"
	case utf8.RuneCountInString(n.Summary) > maxSummaryLength:
		return "o resumo vai até 255 caracteres"
	case strings.ContainsAny(n.Summary, "\r\n"):
		return "o resumo tem uma linha só"
	case utf8.RuneCountInString(n.Description) > maxIssueDescriptionLength:
		return "a descrição vai até 10000 caracteres"
	}
	return ""
}
