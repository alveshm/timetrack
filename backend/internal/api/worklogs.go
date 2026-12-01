package api

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
)

// Envio de worklogs ao Jira (M13). O envio em si é do worker; a API mostra o
// estado de cada bloco (TimeEntry.jiraSync), resume os envios da pessoa e
// põe um bloco de novo na fila.

// maxFailedWorklogs é quantos envios parados o resumo lista.
const maxFailedWorklogs = 50

// RetryJiraWorklog põe o bloco da pessoa de novo na fila de envio.
func (s *Server) RetryJiraWorklog(ctx context.Context, req RetryJiraWorklogRequestObject) (RetryJiraWorklogResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return RetryJiraWorklog401JSONResponse{unauthenticated()}, nil
	}
	_, err := db.New(s.store).RetryWorklog(ctx, db.RetryWorklogParams{TimeEntryID: req.Id, UserID: p.UserID})
	if errors.Is(err, pgx.ErrNoRows) {
		return RetryJiraWorklog404JSONResponse{NotFoundJSONResponse{
			Code: "not_found", Message: "não há worklog deste lançamento para enviar ao Jira",
		}}, nil
	}
	if err != nil {
		return nil, err
	}
	return RetryJiraWorklog202JSONResponse{Status: JiraWorklogSyncStatus("pending")}, nil
}

// GetJiraWorklogSummary conta os envios da pessoa e lista os parados.
func (s *Server) GetJiraWorklogSummary(ctx context.Context, _ GetJiraWorklogSummaryRequestObject) (GetJiraWorklogSummaryResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return GetJiraWorklogSummary401JSONResponse{unauthenticated()}, nil
	}
	q := db.New(s.store)
	counts, err := q.CountWorklogsByStatus(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	out := JiraWorklogSummary{FailedItems: []JiraWorklogFailure{}}
	for _, c := range counts {
		switch c.SyncStatus {
		case "pending":
			out.Pending = int(c.Total)
		case "synced":
			out.Synced = int(c.Total)
		case "failed":
			out.Failed = int(c.Total)
		}
	}
	if out.Failed == 0 {
		return GetJiraWorklogSummary200JSONResponse(out), nil
	}
	rows, err := q.ListFailedWorklogs(ctx, db.ListFailedWorklogsParams{UserID: p.UserID, MaxRows: maxFailedWorklogs})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		f := JiraWorklogFailure{
			EntryId:   r.ExternalLink.TimeEntryID,
			StartedAt: r.StartedAt,
			Deleted:   r.DeletedAt != nil,
			ErrorCode: JiraWorklogSyncError(r.ExternalLink.ErrorCode),
			Error:     r.ExternalLink.LastError,
		}
		if r.EndedAt != nil {
			f.EndedAt = *r.EndedAt
		}
		if r.DurationMin != nil {
			f.DurationMin = int(*r.DurationMin)
		}
		if r.IssueKey != nil {
			f.JiraIssue = &TimeEntryIssue{Key: *r.IssueKey, Summary: deref(r.IssueSummary), ProjectKey: deref(r.IssueProjectKey)}
		}
		out.FailedItems = append(out.FailedItems, f)
	}
	return GetJiraWorklogSummary200JSONResponse(out), nil
}

// jiraSync monta o estado do envio de um bloco; nil quando o bloco não tem
// worklog (atividade interna ou timer rodando).
func jiraSync(r db.GetTimeEntryViewRow) *JiraWorklogSync {
	if r.JiraSyncStatus == nil {
		return nil
	}
	out := &JiraWorklogSync{Status: JiraWorklogSyncStatus(*r.JiraSyncStatus), SyncedAt: r.JiraSyncedAt}
	if r.JiraSyncErrorCode != nil && *r.JiraSyncErrorCode != "" {
		code := JiraWorklogSyncError(*r.JiraSyncErrorCode)
		out.ErrorCode = &code
		out.Error = r.JiraSyncError
	}
	return out
}
