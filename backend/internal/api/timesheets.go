package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
)

// Aprovação semanal (M15).
//
// A pessoa envia a semana (segunda 00:00 até a segunda seguinte, no fuso
// dela); um gestor de uma equipe dela ou um admin aprova ou devolve com um
// comentário. Semana enviada ou aprovada fica travada pelo gatilho
// time_entries_check_locks (migração 00009), que também aplica o período
// fechado pelo admin. Os handlers aqui só mudam a situação e os status.
//
// Quem revisa quem segue a mesma regra dos relatórios (M10): admin vê a
// organização toda; os outros, os membros das equipes em que são gestores.
// Ninguém aprova a própria semana.

// Situações de uma semana. Rascunho é a semana sem linha em timesheets.
const (
	sheetDraft     = "draft"
	sheetSubmitted = "submitted"
	sheetApproved  = "approved"
	sheetReturned  = "returned"
)

var (
	errAlreadySubmitted = newEntryError(http.StatusConflict, "already_submitted",
		"a semana já foi enviada e espera aprovação")
	errAlreadyApproved = newEntryError(http.StatusConflict, "already_approved",
		"a semana já foi aprovada")
	errNotSubmitted = newEntryError(http.StatusConflict, "not_submitted",
		"a semana não está enviada para aprovação")
	errSheetTimerRunning = newEntryError(http.StatusConflict, "timer_running",
		"há um timer rodando nesta semana; pare o timer antes de enviar")
	errEmptyWeek = newEntryError(http.StatusUnprocessableEntity, "empty_week",
		"a semana não tem lançamentos para enviar")
	errSelfReview = newEntryError(http.StatusForbidden, "self_review",
		"ninguém aprova a própria semana; peça a um gestor da sua equipe")
	errNotReviewer = newEntryError(http.StatusForbidden, "forbidden",
		"você não é gestor de uma equipe dessa pessoa")
	errPersonNotFound  = newEntryError(http.StatusNotFound, "not_found", "pessoa não encontrada")
	errCommentRequired = newEntryError(http.StatusBadRequest, "comment_required",
		"diga no comentário o que a pessoa precisa corrigir")
	errOnlyAdminReopens = newEntryError(http.StatusConflict, "already_approved",
		"a semana já foi aprovada; só um admin pode devolvê-la")
)

// sheetPerson é a dona da semana.
type sheetPerson struct {
	id              uuid.UUID
	name, email, tz string
}

func toDate(d openapi_types.Date) pgtype.Date { return pgtype.Date{Time: d.Time, Valid: true} }

func checkWeekStart(d openapi_types.Date) error {
	if d.Weekday() != time.Monday {
		return invalid("weekStart precisa ser uma segunda-feira, não %s", d.String())
	}
	return nil
}

func checkComment(c *string) (string, error) {
	if c == nil {
		return "", nil
	}
	s := strings.TrimSpace(*c)
	if utf8.RuneCountInString(s) > MaxDescriptionLength {
		return "", invalid("o comentário vai até %d caracteres", MaxDescriptionLength)
	}
	return s, nil
}

func getPerson(ctx context.Context, q *db.Queries, orgID, userID uuid.UUID) (sheetPerson, error) {
	u, err := q.GetPersonInOrganization(ctx, db.GetPersonInOrganizationParams{OrganizationID: orgID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return sheetPerson{}, errPersonNotFound
	}
	if err != nil {
		return sheetPerson{}, err
	}
	return sheetPerson{id: u.ID, name: u.Name, email: u.Email, tz: u.Timezone}, nil
}

// getSheet devolve a linha da semana, ou nil se ela é rascunho.
func getSheet(ctx context.Context, q *db.Queries, userID uuid.UUID, week openapi_types.Date) (*db.Timesheet, error) {
	ts, err := q.GetTimesheet(ctx, db.GetTimesheetParams{UserID: userID, WeekStart: toDate(week)})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ts, nil
}

func weekEntries(ctx context.Context, q *db.Queries, userID uuid.UUID, tz string, week openapi_types.Date) ([]TimeEntry, error) {
	rows, err := q.ListWeekEntryViews(ctx, db.ListWeekEntryViewsParams{UserID: userID, Timezone: tz, WeekStart: toDate(week)})
	if err != nil {
		return nil, err
	}
	out := make([]TimeEntry, 0, len(rows))
	for _, r := range rows {
		out = append(out, toTimeEntry(db.GetTimeEntryViewRow(r)))
	}
	return out, nil
}

// loadWeek monta a resposta de uma semana: situação, total e blocos.
func loadWeek(ctx context.Context, q *db.Queries, orgID uuid.UUID, who sheetPerson, week openapi_types.Date) (Timesheet, error) {
	ts, err := getSheet(ctx, q, who.id, week)
	if err != nil {
		return Timesheet{}, err
	}
	email := who.email
	out := Timesheet{
		User:      PersonRef{Id: who.id, Name: who.name, Email: &email},
		WeekStart: week,
		Timezone:  who.tz,
		Status:    sheetDraft,
	}
	if ts != nil {
		out.Timezone = ts.Timezone
		out.Status = TimesheetStatus(ts.Status)
		out.SubmittedAt = &ts.SubmittedAt
		out.DecidedAt = ts.DecidedAt
		out.Comment = ts.Comment
		if ts.DecidedBy != nil {
			if d, err := getPerson(ctx, q, orgID, *ts.DecidedBy); err == nil {
				out.DecidedBy = &PersonRef{Id: d.id, Name: d.name}
			} else if !errors.Is(err, errPersonNotFound) {
				return Timesheet{}, err
			}
		}
	}
	if out.Entries, err = weekEntries(ctx, q, who.id, out.Timezone, week); err != nil {
		return Timesheet{}, err
	}
	out.EntryCount = len(out.Entries)
	for _, e := range out.Entries {
		if e.DurationMin != nil {
			out.TotalMin += *e.DurationMin
		}
	}
	return out, nil
}

func setWeekStatus(ctx context.Context, q *db.Queries, userID uuid.UUID, tz string, week openapi_types.Date, status string) error {
	_, err := q.SetWeekEntriesStatus(ctx, db.SetWeekEntriesStatusParams{
		Status: status, UserID: userID, Timezone: tz, WeekStart: toDate(week),
	})
	return err
}

// reviewTarget confere se p pode revisar as semanas de userID.
func reviewTarget(ctx context.Context, q *db.Queries, p auth.Principal, userID uuid.UUID) (sheetPerson, error) {
	if userID == p.UserID {
		return sheetPerson{}, errSelfReview
	}
	who, err := getPerson(ctx, q, p.OrganizationID, userID)
	if err != nil {
		return sheetPerson{}, err
	}
	if p.IsAdmin() {
		return who, nil
	}
	ids, err := q.ListManagedUserIDs(ctx, db.ListManagedUserIDsParams{OrganizationID: p.OrganizationID, UserID: p.UserID})
	if err != nil {
		return sheetPerson{}, err
	}
	if !slices.Contains(ids, userID) {
		return sheetPerson{}, errNotReviewer
	}
	return who, nil
}

// asEntryError separa os erros que viram resposta 4xx dos inesperados.
func asEntryError(err error) (*entryError, Error, bool) {
	var e *entryError
	if !errors.As(err, &e) {
		return nil, Error{}, false
	}
	return e, Error{Code: e.code, Message: e.msg}, true
}

// ---------- A semana da pessoa logada ----------

// GetMyTimesheet devolve a semana da pessoa logada.
func (s *Server) GetMyTimesheet(ctx context.Context, req GetMyTimesheetRequestObject) (GetMyTimesheetResponseObject, error) {
	var out Timesheet
	err := func() error {
		p, err := principal(ctx)
		if err != nil {
			return err
		}
		if err := checkWeekStart(req.WeekStart); err != nil {
			return err
		}
		q, err := s.queries()
		if err != nil {
			return err
		}
		who, err := getPerson(ctx, q, p.OrganizationID, p.UserID)
		if err != nil {
			return err
		}
		out, err = loadWeek(ctx, q, p.OrganizationID, who, req.WeekStart)
		return err
	}()
	if e, body, ok := asEntryError(err); ok {
		switch e.status {
		case http.StatusBadRequest:
			return GetMyTimesheet400JSONResponse{BadRequestJSONResponse(body)}, nil
		case http.StatusUnauthorized, http.StatusNotFound:
			return GetMyTimesheet401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return GetMyTimesheet200JSONResponse(out), nil
}

// SubmitTimesheet envia a semana da pessoa logada e trava os blocos.
func (s *Server) SubmitTimesheet(ctx context.Context, req SubmitTimesheetRequestObject) (SubmitTimesheetResponseObject, error) {
	var out Timesheet
	err := func() error {
		p, err := principal(ctx)
		if err != nil {
			return err
		}
		if err := checkWeekStart(req.WeekStart); err != nil {
			return err
		}
		return s.inTx(ctx, func(q *db.Queries) error {
			if err := q.LockPersonWeeks(ctx, p.UserID); err != nil {
				return err
			}
			who, err := getPerson(ctx, q, p.OrganizationID, p.UserID)
			if err != nil {
				return err
			}
			ts, err := getSheet(ctx, q, p.UserID, req.WeekStart)
			if err != nil {
				return err
			}
			if ts != nil {
				switch ts.Status {
				case sheetSubmitted:
					return errAlreadySubmitted
				case sheetApproved:
					return errAlreadyApproved
				}
			}
			entries, err := weekEntries(ctx, q, p.UserID, who.tz, req.WeekStart)
			if err != nil {
				return err
			}
			if len(entries) == 0 {
				return errEmptyWeek
			}
			for _, e := range entries {
				if e.EndedAt == nil {
					return errSheetTimerRunning
				}
			}
			row, err := q.SubmitTimesheet(ctx, db.SubmitTimesheetParams{
				OrganizationID: p.OrganizationID, UserID: p.UserID, WeekStart: toDate(req.WeekStart), Timezone: who.tz,
			})
			if err != nil {
				return err
			}
			if err := setWeekStatus(ctx, q, p.UserID, who.tz, req.WeekStart, sheetSubmitted); err != nil {
				return err
			}
			if err := audit(ctx, q, p, "timesheet", row.ID, "submit", map[string]any{"weekStart": req.WeekStart.String()}); err != nil {
				return err
			}
			out, err = loadWeek(ctx, q, p.OrganizationID, who, req.WeekStart)
			return err
		})
	}()
	if e, body, ok := asEntryError(err); ok {
		switch e.status {
		case http.StatusBadRequest:
			return SubmitTimesheet400JSONResponse{BadRequestJSONResponse(body)}, nil
		case http.StatusUnauthorized, http.StatusNotFound:
			return SubmitTimesheet401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
		case http.StatusConflict:
			return SubmitTimesheet409JSONResponse{TimesheetConflictJSONResponse(body)}, nil
		case http.StatusUnprocessableEntity:
			return SubmitTimesheet422JSONResponse{UnprocessableJSONResponse(body)}, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return SubmitTimesheet200JSONResponse(out), nil
}

// WithdrawTimesheet cancela o envio de uma semana que ninguém aprovou ainda.
func (s *Server) WithdrawTimesheet(ctx context.Context, req WithdrawTimesheetRequestObject) (WithdrawTimesheetResponseObject, error) {
	var out Timesheet
	err := func() error {
		p, err := principal(ctx)
		if err != nil {
			return err
		}
		if err := checkWeekStart(req.WeekStart); err != nil {
			return err
		}
		return s.inTx(ctx, func(q *db.Queries) error {
			if err := q.LockPersonWeeks(ctx, p.UserID); err != nil {
				return err
			}
			who, err := getPerson(ctx, q, p.OrganizationID, p.UserID)
			if err != nil {
				return err
			}
			ts, err := getSheet(ctx, q, p.UserID, req.WeekStart)
			if err != nil {
				return err
			}
			switch {
			case ts == nil || ts.Status == sheetReturned:
				return errNotSubmitted
			case ts.Status == sheetApproved:
				return errAlreadyApproved
			}
			if err := setWeekStatus(ctx, q, p.UserID, ts.Timezone, req.WeekStart, sheetDraft); err != nil {
				return err
			}
			if err := q.DeleteTimesheet(ctx, ts.ID); err != nil {
				return err
			}
			if err := audit(ctx, q, p, "timesheet", ts.ID, "withdraw", map[string]any{"weekStart": req.WeekStart.String()}); err != nil {
				return err
			}
			out, err = loadWeek(ctx, q, p.OrganizationID, who, req.WeekStart)
			return err
		})
	}()
	if e, body, ok := asEntryError(err); ok {
		switch e.status {
		case http.StatusBadRequest:
			return WithdrawTimesheet400JSONResponse{BadRequestJSONResponse(body)}, nil
		case http.StatusUnauthorized, http.StatusNotFound:
			return WithdrawTimesheet401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
		case http.StatusConflict:
			return WithdrawTimesheet409JSONResponse{TimesheetConflictJSONResponse(body)}, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return WithdrawTimesheet200JSONResponse(out), nil
}

// ---------- Visão do gestor ----------

// ListTeamTimesheets lista a semana de cada pessoa que quem pede pode revisar.
func (s *Server) ListTeamTimesheets(ctx context.Context, req ListTeamTimesheetsRequestObject) (ListTeamTimesheetsResponseObject, error) {
	var out TeamTimesheetList
	err := func() error {
		p, err := principal(ctx)
		if err != nil {
			return err
		}
		week := req.Params.WeekStart
		if err := checkWeekStart(week); err != nil {
			return err
		}
		q, err := s.queries()
		if err != nil {
			return err
		}
		params := db.ListReviewableWeeksParams{
			WeekStart: toDate(week), OrganizationID: p.OrganizationID, ReviewerID: p.UserID,
			AllUsers: p.IsAdmin(), UserIds: []uuid.UUID{},
		}
		if !p.IsAdmin() {
			if params.UserIds, err = q.ListManagedUserIDs(ctx, db.ListManagedUserIDsParams{
				OrganizationID: p.OrganizationID, UserID: p.UserID,
			}); err != nil {
				return err
			}
		}
		rows, err := q.ListReviewableWeeks(ctx, params)
		if err != nil {
			return err
		}
		out = TeamTimesheetList{WeekStart: week, Items: make([]TeamTimesheetSummary, 0, len(rows))}
		for _, r := range rows {
			email := r.Email
			item := TeamTimesheetSummary{
				User:        PersonRef{Id: r.ID, Name: r.Name, Email: &email},
				Status:      sheetDraft,
				TotalMin:    int(r.TotalMin),
				SubmittedAt: r.SubmittedAt,
				DecidedAt:   r.DecidedAt,
			}
			if r.Status != nil {
				item.Status = TimesheetStatus(*r.Status)
			}
			if r.Comment != nil {
				item.Comment = *r.Comment
			}
			out.Items = append(out.Items, item)
		}
		return nil
	}()
	if e, body, ok := asEntryError(err); ok {
		switch e.status {
		case http.StatusBadRequest:
			return ListTeamTimesheets400JSONResponse{BadRequestJSONResponse(body)}, nil
		case http.StatusUnauthorized:
			return ListTeamTimesheets401JSONResponse{UnauthenticatedJSONResponse(body)}, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return ListTeamTimesheets200JSONResponse(out), nil
}

// GetTeamTimesheet devolve a semana de uma pessoa da equipe, com os blocos.
func (s *Server) GetTeamTimesheet(ctx context.Context, req GetTeamTimesheetRequestObject) (GetTeamTimesheetResponseObject, error) {
	var out Timesheet
	err := func() error {
		p, err := principal(ctx)
		if err != nil {
			return err
		}
		if err := checkWeekStart(req.WeekStart); err != nil {
			return err
		}
		q, err := s.queries()
		if err != nil {
			return err
		}
		who, err := reviewTarget(ctx, q, p, req.UserId)
		if err != nil {
			return err
		}
		out, err = loadWeek(ctx, q, p.OrganizationID, who, req.WeekStart)
		return err
	}()
	if e, body, ok := asEntryError(err); ok {
		switch e.status {
		case http.StatusBadRequest:
			return GetTeamTimesheet400JSONResponse{BadRequestJSONResponse(body)}, nil
		case http.StatusUnauthorized:
			return GetTeamTimesheet401JSONResponse{UnauthenticatedJSONResponse(body)}, nil
		case http.StatusForbidden:
			return GetTeamTimesheet403JSONResponse{ForbiddenJSONResponse(body)}, nil
		case http.StatusNotFound:
			return GetTeamTimesheet404JSONResponse{NotFoundJSONResponse(body)}, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return GetTeamTimesheet200JSONResponse(out), nil
}

// decide aprova ou devolve a semana de outra pessoa.
func (s *Server) decide(ctx context.Context, userID uuid.UUID, week openapi_types.Date, approve bool, rawComment *string) (Timesheet, error) {
	var out Timesheet
	p, err := principal(ctx)
	if err != nil {
		return out, err
	}
	if err := checkWeekStart(week); err != nil {
		return out, err
	}
	comment, err := checkComment(rawComment)
	if err != nil {
		return out, err
	}
	if !approve && comment == "" {
		return out, errCommentRequired
	}
	err = s.inTx(ctx, func(q *db.Queries) error {
		who, err := reviewTarget(ctx, q, p, userID)
		if err != nil {
			return err
		}
		if err := q.LockPersonWeeks(ctx, userID); err != nil {
			return err
		}
		ts, err := getSheet(ctx, q, userID, week)
		if err != nil {
			return err
		}
		if ts == nil || ts.Status == sheetReturned {
			return errNotSubmitted
		}
		if ts.Status == sheetApproved && (approve || !p.IsAdmin()) {
			if approve {
				return errAlreadyApproved
			}
			return errOnlyAdminReopens
		}
		status, entryStatus, action := sheetApproved, sheetApproved, "approve"
		if !approve {
			status, entryStatus, action = sheetReturned, sheetDraft, "return"
		}
		me := p.UserID
		if _, err := q.DecideTimesheet(ctx, db.DecideTimesheetParams{
			Status: status, DecidedBy: &me, Comment: comment, ID: ts.ID,
		}); err != nil {
			return err
		}
		if err := setWeekStatus(ctx, q, userID, ts.Timezone, week, entryStatus); err != nil {
			return err
		}
		if err := audit(ctx, q, p, "timesheet", ts.ID, action, map[string]any{
			"userId": userID, "weekStart": week.String(), "before": ts.Status, "comment": comment,
		}); err != nil {
			return err
		}
		out, err = loadWeek(ctx, q, p.OrganizationID, who, week)
		return err
	})
	return out, err
}

// ApproveTimesheet aprova uma semana enviada; os blocos ficam travados.
func (s *Server) ApproveTimesheet(ctx context.Context, req ApproveTimesheetRequestObject) (ApproveTimesheetResponseObject, error) {
	var comment *string
	if req.Body != nil {
		comment = req.Body.Comment
	}
	out, err := s.decide(ctx, req.UserId, req.WeekStart, true, comment)
	if e, body, ok := asEntryError(err); ok {
		switch e.status {
		case http.StatusBadRequest:
			return ApproveTimesheet400JSONResponse{BadRequestJSONResponse(body)}, nil
		case http.StatusUnauthorized:
			return ApproveTimesheet401JSONResponse{UnauthenticatedJSONResponse(body)}, nil
		case http.StatusForbidden:
			return ApproveTimesheet403JSONResponse{ForbiddenJSONResponse(body)}, nil
		case http.StatusNotFound:
			return ApproveTimesheet404JSONResponse{NotFoundJSONResponse(body)}, nil
		case http.StatusConflict:
			return ApproveTimesheet409JSONResponse{TimesheetConflictJSONResponse(body)}, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return ApproveTimesheet200JSONResponse(out), nil
}

// ReturnTimesheet devolve a semana com um comentário; os blocos destravam.
func (s *Server) ReturnTimesheet(ctx context.Context, req ReturnTimesheetRequestObject) (ReturnTimesheetResponseObject, error) {
	var comment *string
	if req.Body != nil {
		comment = req.Body.Comment
	}
	out, err := s.decide(ctx, req.UserId, req.WeekStart, false, comment)
	if e, body, ok := asEntryError(err); ok {
		switch e.status {
		case http.StatusBadRequest:
			return ReturnTimesheet400JSONResponse{BadRequestJSONResponse(body)}, nil
		case http.StatusUnauthorized:
			return ReturnTimesheet401JSONResponse{UnauthenticatedJSONResponse(body)}, nil
		case http.StatusForbidden:
			return ReturnTimesheet403JSONResponse{ForbiddenJSONResponse(body)}, nil
		case http.StatusNotFound:
			return ReturnTimesheet404JSONResponse{NotFoundJSONResponse(body)}, nil
		case http.StatusConflict:
			return ReturnTimesheet409JSONResponse{TimesheetConflictJSONResponse(body)}, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return ReturnTimesheet200JSONResponse(out), nil
}

// ---------- Período fechado ----------

func closedPeriodOf(ctx context.Context, q *db.Queries, orgID uuid.UUID) (ClosedPeriod, error) {
	c, err := q.GetClosedPeriod(ctx, orgID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ClosedPeriod{}, nil
	}
	if err != nil {
		return ClosedPeriod{}, err
	}
	return ClosedPeriod{ClosedThrough: &openapi_types.Date{Time: c.ClosedThrough.Time}}, nil
}

// GetClosedPeriod diz até que dia as horas da organização estão fechadas.
func (s *Server) GetClosedPeriod(ctx context.Context, _ GetClosedPeriodRequestObject) (GetClosedPeriodResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return GetClosedPeriod401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
	}
	q, err := s.queries()
	if err != nil {
		return nil, err
	}
	out, err := closedPeriodOf(ctx, q, p.OrganizationID)
	if err != nil {
		return nil, err
	}
	return GetClosedPeriod200JSONResponse(out), nil
}

// SetClosedPeriod fecha as horas até um dia, ou reabre tudo com null (admin).
func (s *Server) SetClosedPeriod(ctx context.Context, req SetClosedPeriodRequestObject) (SetClosedPeriodResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return SetClosedPeriod401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
	}
	if !p.IsAdmin() {
		return SetClosedPeriod403JSONResponse{ForbiddenJSONResponse(errForbiddenAdmin)}, nil
	}
	var out ClosedPeriod
	err := s.inTx(ctx, func(q *db.Queries) error {
		before, err := closedPeriodOf(ctx, q, p.OrganizationID)
		if err != nil {
			return err
		}
		if req.Body == nil || req.Body.ClosedThrough == nil {
			if _, err := q.DeleteClosedPeriod(ctx, p.OrganizationID); err != nil {
				return err
			}
		} else {
			me := p.UserID
			if _, err := q.SetClosedPeriod(ctx, db.SetClosedPeriodParams{
				OrganizationID: p.OrganizationID, ClosedThrough: toDate(*req.Body.ClosedThrough), UpdatedBy: &me,
			}); err != nil {
				return err
			}
		}
		if out, err = closedPeriodOf(ctx, q, p.OrganizationID); err != nil {
			return err
		}
		return audit(ctx, q, p, "closed_period", p.OrganizationID, "update", map[string]any{
			"before": before.ClosedThrough, "after": out.ClosedThrough,
		})
	})
	if err != nil {
		return nil, err
	}
	return SetClosedPeriod200JSONResponse(out), nil
}
