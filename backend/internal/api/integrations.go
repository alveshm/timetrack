package api

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/jira"
)

// JiraIntegration é o que os handlers de integração precisam. *jira.Service satisfaz.
type JiraIntegration interface {
	Status(ctx context.Context, userID uuid.UUID) (jira.Status, error)
	Verify(ctx context.Context, p auth.Principal) (jira.Status, error)
	Disconnect(ctx context.Context, p auth.Principal) error
	// Picker monta o seletor de issues (M08).
	Picker(ctx context.Context, p auth.Principal, q string, limit int) (jira.PickerResult, error)
	// CreatableProjects e CreateIssue criam issues pelo sistema (M12).
	CreatableProjects(ctx context.Context, p auth.Principal, q string) ([]jira.Project, error)
	CreateIssue(ctx context.Context, p auth.Principal, n jira.NewIssue) (jira.Created, error)
}

// WithJira liga a integração com o Jira aos handlers.
func (s *Server) WithJira(j JiraIntegration) *Server {
	s.jira = j
	return s
}

func unauthenticated() UnauthenticatedJSONResponse {
	return UnauthenticatedJSONResponse{Code: "unauthenticated", Message: "faça login para continuar"}
}

// GetJiraConnection devolve o estado da conexão da pessoa da sessão.
func (s *Server) GetJiraConnection(ctx context.Context, _ GetJiraConnectionRequestObject) (GetJiraConnectionResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return GetJiraConnection401JSONResponse{unauthenticated()}, nil
	}
	st := jira.Status{State: jira.StateNotConfigured}
	if s.jira != nil {
		var err error
		if st, err = s.jira.Status(ctx, p.UserID); err != nil {
			return nil, err
		}
	}
	return GetJiraConnection200JSONResponse(jiraConnection(st)), nil
}

// VerifyJiraConnection chama o Jira para testar a conexão.
func (s *Server) VerifyJiraConnection(ctx context.Context, _ VerifyJiraConnectionRequestObject) (VerifyJiraConnectionResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return VerifyJiraConnection401JSONResponse{unauthenticated()}, nil
	}
	if s.jira == nil {
		return VerifyJiraConnection409JSONResponse{Code: "jira_not_configured", Message: "a integração com o Jira não está configurada"}, nil
	}
	st, err := s.jira.Verify(ctx, p)
	switch {
	case errors.Is(err, jira.ErrNotConfigured):
		return VerifyJiraConnection409JSONResponse{Code: "jira_not_configured", Message: "a integração com o Jira não está configurada"}, nil
	case errors.Is(err, jira.ErrNotConnected):
		return VerifyJiraConnection409JSONResponse{Code: "jira_not_connected", Message: "conecte o Jira antes de testar"}, nil
	case err != nil:
		msg := "o Jira não respondeu; tente de novo em instantes"
		if s.exposeErrors {
			msg = err.Error()
		}
		return VerifyJiraConnection502JSONResponse{Code: "jira_unavailable", Message: msg}, nil
	}
	return VerifyJiraConnection200JSONResponse(jiraConnection(st)), nil
}

// DeleteJiraConnection desconecta o Jira da pessoa da sessão.
func (s *Server) DeleteJiraConnection(ctx context.Context, _ DeleteJiraConnectionRequestObject) (DeleteJiraConnectionResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return DeleteJiraConnection401JSONResponse{unauthenticated()}, nil
	}
	if s.jira != nil {
		if err := s.jira.Disconnect(ctx, p); err != nil {
			return nil, err
		}
	}
	return DeleteJiraConnection204Response{}, nil
}

func jiraConnection(st jira.Status) JiraConnection {
	c := JiraConnection{Status: JiraConnectionStatus(st.State), ConnectUrl: jira.ConnectPath}
	if st.State != jira.StateConnected && st.State != jira.StateNeedsReauth {
		return c
	}
	c.Site = &JiraSite{Id: st.SiteID, Url: st.SiteURL, Name: st.SiteName}
	c.Account = &JiraAccount{AccountId: st.AccountID, DisplayName: st.DisplayName}
	at := st.ConnectedAt
	c.ConnectedAt = &at
	if st.LastError != "" {
		e := st.LastError
		c.LastError = &e
	}
	return c
}
