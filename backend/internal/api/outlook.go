package api

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/outlook"
)

// OutlookIntegration é o que os handlers do Outlook precisam (M14).
// *outlook.Service satisfaz.
type OutlookIntegration interface {
	Status(ctx context.Context, userID uuid.UUID) (outlook.Status, error)
	RequestSync(ctx context.Context, userID uuid.UUID) error
	Disconnect(ctx context.Context, p auth.Principal) error
}

// WithOutlook liga as sugestões do Outlook aos handlers. Sem ela a conexão
// responde not_configured; a lista de sugestões funciona do mesmo jeito (vazia).
func WithOutlook(o OutlookIntegration) Option {
	return func(s *Server) { s.outlook = o }
}

// GetOutlookConnection devolve o estado da conexão da pessoa da sessão.
func (s *Server) GetOutlookConnection(ctx context.Context, _ GetOutlookConnectionRequestObject) (GetOutlookConnectionResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return GetOutlookConnection401JSONResponse{unauthenticated()}, nil
	}
	st, err := s.outlookStatus(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	return GetOutlookConnection200JSONResponse(outlookConnection(st)), nil
}

// SyncOutlookCalendar pede uma leitura da agenda.
func (s *Server) SyncOutlookCalendar(ctx context.Context, _ SyncOutlookCalendarRequestObject) (SyncOutlookCalendarResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return SyncOutlookCalendar401JSONResponse{unauthenticated()}, nil
	}
	err := outlook.ErrNotConfigured
	if s.outlook != nil {
		err = s.outlook.RequestSync(ctx, p.UserID)
	}
	switch {
	case errors.Is(err, outlook.ErrNotConfigured):
		return SyncOutlookCalendar409JSONResponse{Code: "outlook_not_configured", Message: "a integração com o Outlook não está configurada"}, nil
	case errors.Is(err, outlook.ErrNotConnected):
		return SyncOutlookCalendar409JSONResponse{Code: "outlook_not_connected", Message: "conecte a agenda do Outlook antes de sincronizar"}, nil
	case errors.Is(err, outlook.ErrNeedsReauth):
		return SyncOutlookCalendar409JSONResponse{Code: "outlook_needs_reauth", Message: "conecte a agenda do Outlook de novo"}, nil
	case err != nil:
		return nil, err
	}
	st, err := s.outlookStatus(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	return SyncOutlookCalendar202JSONResponse(outlookConnection(st)), nil
}

// DeleteOutlookConnection desconecta a agenda do Outlook da pessoa da sessão.
func (s *Server) DeleteOutlookConnection(ctx context.Context, _ DeleteOutlookConnectionRequestObject) (DeleteOutlookConnectionResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return DeleteOutlookConnection401JSONResponse{unauthenticated()}, nil
	}
	if s.outlook != nil {
		if err := s.outlook.Disconnect(ctx, p); err != nil {
			return nil, err
		}
	}
	return DeleteOutlookConnection204Response{}, nil
}

func (s *Server) outlookStatus(ctx context.Context, userID uuid.UUID) (outlook.Status, error) {
	if s.outlook == nil {
		return outlook.Status{State: outlook.StateNotConfigured}, nil
	}
	return s.outlook.Status(ctx, userID)
}

func outlookConnection(st outlook.Status) OutlookConnection {
	c := OutlookConnection{
		Status:        OutlookConnectionStatus(st.State),
		ConnectUrl:    outlook.ConnectPath,
		Notifications: st.Notifications,
		LastSyncedAt:  st.LastSyncedAt,
	}
	if st.State != outlook.StateConnected && st.State != outlook.StateNeedsReauth {
		return c
	}
	c.Account = &OutlookAccount{DisplayName: st.DisplayName, Email: st.Email}
	at := st.ConnectedAt
	c.ConnectedAt = &at
	if st.LastError != "" {
		e := st.LastError
		c.LastError = &e
	}
	return c
}

// ListCalendarSuggestions devolve as sugestões abertas da pessoa no intervalo.
func (s *Server) ListCalendarSuggestions(ctx context.Context, req ListCalendarSuggestionsRequestObject) (ListCalendarSuggestionsResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return ListCalendarSuggestions401JSONResponse{unauthenticated()}, nil
	}
	from, to := req.Params.From, req.Params.To
	if !from.Before(to) {
		return ListCalendarSuggestions400JSONResponse{BadRequestJSONResponse(apiError("bad_request", "from precisa ser antes de to"))}, nil
	}
	if to.Sub(from) > MaxListRange {
		return ListCalendarSuggestions400JSONResponse{BadRequestJSONResponse(apiError("bad_request", "o intervalo vai até 62 dias"))}, nil
	}
	q, err := s.queries()
	if err != nil {
		return nil, err
	}
	rows, err := q.ListOpenCalendarSuggestions(ctx, db.ListOpenCalendarSuggestionsParams{UserID: p.UserID, RangeFrom: from, RangeTo: to})
	if err != nil {
		return nil, err
	}
	items := make([]CalendarSuggestion, 0, len(rows))
	for _, r := range rows {
		items = append(items, toSuggestion(r))
	}
	return ListCalendarSuggestions200JSONResponse{Items: items}, nil
}

// AcceptCalendarSuggestion liga a sugestão ao lançamento criado a partir dela.
func (s *Server) AcceptCalendarSuggestion(ctx context.Context, req AcceptCalendarSuggestionRequestObject) (AcceptCalendarSuggestionResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return AcceptCalendarSuggestion401JSONResponse{unauthenticated()}, nil
	}
	q, err := s.queries()
	if err != nil {
		return nil, err
	}
	entryID := req.Body.TimeEntryId
	mine, err := q.TimeEntryBelongsTo(ctx, db.TimeEntryBelongsToParams{ID: entryID, UserID: p.UserID})
	if err != nil {
		return nil, err
	}
	if !mine {
		return AcceptCalendarSuggestion422JSONResponse(apiError("time_entry_unknown", "o lançamento não existe")), nil
	}
	row, err := q.SetCalendarSuggestionStatus(ctx, db.SetCalendarSuggestionStatusParams{
		Status: string(SuggestionAccepted), TimeEntryID: &entryID, ID: req.SuggestionId, UserID: p.UserID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return AcceptCalendarSuggestion404JSONResponse{NotFoundJSONResponse(apiError("not_found", "sugestão não encontrada"))}, nil
	}
	if err != nil {
		return nil, err
	}
	return AcceptCalendarSuggestion200JSONResponse(toSuggestion(row)), nil
}

// DismissCalendarSuggestion ignora a sugestão.
func (s *Server) DismissCalendarSuggestion(ctx context.Context, req DismissCalendarSuggestionRequestObject) (DismissCalendarSuggestionResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return DismissCalendarSuggestion401JSONResponse{unauthenticated()}, nil
	}
	q, err := s.queries()
	if err != nil {
		return nil, err
	}
	row, err := q.SetCalendarSuggestionStatus(ctx, db.SetCalendarSuggestionStatusParams{
		Status: string(SuggestionDismissed), ID: req.SuggestionId, UserID: p.UserID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return DismissCalendarSuggestion404JSONResponse{NotFoundJSONResponse(apiError("not_found", "sugestão não encontrada"))}, nil
	}
	if err != nil {
		return nil, err
	}
	return DismissCalendarSuggestion200JSONResponse(toSuggestion(row)), nil
}

func toSuggestion(r db.CalendarSuggestion) CalendarSuggestion {
	out := CalendarSuggestion{
		Id:          r.ID,
		Source:      CalendarSuggestionSource(r.Source),
		Subject:     r.Subject,
		StartsAt:    r.StartsAt,
		EndsAt:      r.EndsAt,
		Location:    r.Location,
		Organizer:   r.Organizer,
		Status:      CalendarSuggestionStatus(r.Status),
		TimeEntryId: r.TimeEntryID,
	}
	if r.WebLink != "" {
		link := r.WebLink
		out.WebLink = &link
	}
	return out
}
