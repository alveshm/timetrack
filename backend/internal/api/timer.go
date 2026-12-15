package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/timer"
)

// WithTimer liga as rotas /timer (M09). Precisa de WithTimeEntries, que traz o
// banco e o resolvedor de issues. hub entrega as mudanças em GET /timer/events;
// com hub nil, o fluxo manda só o estado inicial e os pings.
func WithTimer(hub *TimerHub) Option {
	return func(s *Server) { s.timerHub = hub }
}

var (
	errTimerOverlap = newEntryError(http.StatusConflict, "overlap",
		"você já tem um lançamento agora ou mais tarde; o timer rodando ocuparia esse horário")
	errNothingToResume = newEntryError(http.StatusConflict, "nothing_to_resume",
		"escolha uma issue para dar play")
)

// GetTimer devolve o estado do timer da pessoa logada.
func (s *Server) GetTimer(ctx context.Context, _ GetTimerRequestObject) (GetTimerResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return GetTimer401JSONResponse{UnauthenticatedJSONResponse{Code: "unauthenticated", Message: err.(*entryError).msg}}, nil
	}
	st, err := s.timerState(ctx, db.New(s.entries.db), p)
	if err != nil {
		return nil, err
	}
	return GetTimer200JSONResponse(st), nil
}

// StartTimer dá play numa issue ou atividade, ou retoma o timer pausado.
func (s *Server) StartTimer(ctx context.Context, req StartTimerRequestObject) (StartTimerResponseObject, error) {
	var out TimerState
	err := func() error {
		p, err := principal(ctx)
		if err != nil {
			return err
		}
		var body TimerStart
		if req.Body != nil {
			body = *req.Body
		}
		key, err := normalizeIssueKey(body.JiraIssueKey)
		if err != nil {
			return err
		}
		if key != nil && body.ActivityId != nil {
			return invalid("informe jiraIssueKey ou activityId, só um dos dois")
		}
		if body.Description != nil && utf8.RuneCountInString(*body.Description) > MaxDescriptionLength {
			return invalid("a descrição vai até %d caracteres", MaxDescriptionLength)
		}
		s.prefetchIssues(ctx, p, key)
		return s.timerTx(ctx, p, &out, func(q *db.Queries) (timer.Result, error) {
			var target *timer.Target
			if key != nil || body.ActivityId != nil {
				issueID, activityID, err := s.entries.resolveTarget(ctx, q, p, key, body.ActivityId)
				if err != nil {
					return timer.Result{}, err
				}
				target = &timer.Target{JiraIssueID: issueID, ActivityID: activityID}
			}
			return timer.Start(ctx, q, person(p), target, body.Description, s.entries.now())
		})
	}()
	if err != nil {
		var e *entryError
		if !errors.As(err, &e) {
			return nil, err
		}
		body := Error{Code: e.code, Message: e.msg}
		switch e.status {
		case http.StatusBadRequest:
			return StartTimer400JSONResponse{BadRequestJSONResponse(body)}, nil
		case http.StatusUnauthorized:
			return StartTimer401JSONResponse{UnauthenticatedJSONResponse(body)}, nil
		case http.StatusConflict:
			return StartTimer409JSONResponse(body), nil
		case http.StatusUnprocessableEntity:
			return StartTimer422JSONResponse{UnprocessableJSONResponse(body)}, nil
		}
		return nil, err
	}
	return StartTimer200JSONResponse(out), nil
}

// PauseTimer fecha o trecho aberto e deixa a issue na barra.
func (s *Server) PauseTimer(ctx context.Context, _ PauseTimerRequestObject) (PauseTimerResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return PauseTimer401JSONResponse{UnauthenticatedJSONResponse{Code: "unauthenticated", Message: err.(*entryError).msg}}, nil
	}
	var out TimerState
	if err := s.timerTx(ctx, p, &out, func(q *db.Queries) (timer.Result, error) {
		return timer.Pause(ctx, q, person(p), s.entries.now())
	}); err != nil {
		return nil, err
	}
	return PauseTimer200JSONResponse(out), nil
}

// StopTimer fecha o trecho aberto e limpa a barra.
func (s *Server) StopTimer(ctx context.Context, _ StopTimerRequestObject) (StopTimerResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return StopTimer401JSONResponse{UnauthenticatedJSONResponse{Code: "unauthenticated", Message: err.(*entryError).msg}}, nil
	}
	var out TimerState
	if err := s.timerTx(ctx, p, &out, func(q *db.Queries) (timer.Result, error) {
		return timer.Stop(ctx, q, person(p), s.entries.now())
	}); err != nil {
		return nil, err
	}
	return StopTimer200JSONResponse(out), nil
}

// timerTx roda op numa transação e grava em out o estado resultante.
func (s *Server) timerTx(ctx context.Context, p auth.Principal, out *TimerState, op func(q *db.Queries) (timer.Result, error)) error {
	tx, err := s.entries.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)
	res, err := op(q)
	if err != nil {
		var pgErr *pgconn.PgError
		switch {
		case errors.As(err, &pgErr) && pgErr.ConstraintName == "time_entries_no_overlap":
			return errTimerOverlap
		case errors.Is(err, timer.ErrNothingToResume):
			return errNothingToResume
		case errors.As(err, &pgErr) && pgErr.ConstraintName == "time_entries_week_locked":
			return errWeekLocked
		case errors.As(err, &pgErr) && pgErr.ConstraintName == "time_entries_period_closed":
			return errPeriodClosed
		}
		return err
	}
	st, err := s.timerState(ctx, q, p)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if res.Discarded {
		st.DiscardedShortSegment = &res.Discarded
	}
	*out = st
	return nil
}

func person(p auth.Principal) timer.Person {
	return timer.Person{UserID: p.UserID, OrganizationID: p.OrganizationID}
}

// timerState lê o estado do timer: rodando (trecho aberto), pausado (linha em
// timers sem trecho aberto) ou parado.
func (s *Server) timerState(ctx context.Context, q *db.Queries, p auth.Principal) (TimerState, error) {
	st := TimerState{Status: Idle, ServerTime: s.entries.now().UTC()}

	saved, err := q.GetTimer(ctx, p.UserID)
	hasSaved := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return st, err
	}
	open, err := q.GetOpenTimerView(ctx, p.UserID)
	hasOpen := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return st, err
	}

	var target timer.Target
	var since time.Time
	switch {
	case hasOpen:
		e := toTimeEntry(db.GetTimeEntryViewRow(open))
		st.Status = Running
		st.Entry = &e
		st.JiraIssue, st.Activity, st.Description = e.JiraIssue, e.Activity, e.Description
		target = timer.Target{JiraIssueID: open.TimeEntry.JiraIssueID, ActivityID: open.TimeEntry.ActivityID}
		since = open.TimeEntry.StartedAt
		if hasSaved && target.Same(timer.Target{JiraIssueID: saved.JiraIssueID, ActivityID: saved.ActivityID}) {
			if saved.SessionStartedAt.Before(since) {
				since = saved.SessionStartedAt
			}
			st.ForgottenAt = saved.ForgottenNotifiedAt
		}
	case hasSaved:
		t, err := q.GetTimerTarget(ctx, p.UserID)
		if err != nil {
			return st, err
		}
		st.Status = Paused
		st.Description = saved.Description
		st.AutoPausedAt = saved.AutoPausedAt
		if t.IssueKey != nil {
			st.JiraIssue = &TimeEntryIssue{Key: *t.IssueKey, Summary: deref(t.IssueSummary), ProjectKey: deref(t.IssueProjectKey)}
		}
		if saved.ActivityID != nil {
			st.Activity = &TimeEntryActivity{Id: *saved.ActivityID, Name: deref(t.ActivityName)}
		}
		target = timer.Target{JiraIssueID: saved.JiraIssueID, ActivityID: saved.ActivityID}
		since = saved.SessionStartedAt
	default:
		return st, nil
	}

	st.SessionStartedAt = &since
	st.AccumulatedSec, err = q.SumTimerSegments(ctx, db.SumTimerSegmentsParams{
		UserID: p.UserID, Since: since, JiraIssueID: target.JiraIssueID, ActivityID: target.ActivityID,
	})
	return st, err
}

// ---------- Server-Sent Events ----------

// GetTimerEvents abre o fluxo de mudanças do timer da pessoa.
func (s *Server) GetTimerEvents(ctx context.Context, _ GetTimerEventsRequestObject) (GetTimerEventsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return GetTimerEvents401JSONResponse{UnauthenticatedJSONResponse{Code: "unauthenticated", Message: err.(*entryError).msg}}, nil
	}
	return timerStream{s: s, ctx: ctx, p: p}, nil
}

// timerStream escreve o fluxo text/event-stream. É uma resposta própria (e não
// a gerada, que só copia um io.Reader) porque cada evento precisa sair na hora,
// com Flush.
type timerStream struct {
	s   *Server
	ctx context.Context
	p   auth.Principal
}

func (t timerStream) VisitGetTimerEventsResponse(w http.ResponseWriter) error {
	ctx, s := t.ctx, t.s
	ping, maxStream := 25*time.Second, 10*time.Minute
	var changed <-chan struct{}
	var hubDone <-chan struct{}
	if s.timerHub != nil {
		ch, cancel := s.timerHub.Subscribe(t.p.UserID)
		defer cancel()
		changed, hubDone = ch, s.timerHub.Done()
		ping, maxStream = s.timerHub.PingInterval, s.timerHub.MaxStream
	}

	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	// Nginx e outros proxies não seguram o fluxo no buffer.
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	// Depois do cabeçalho não dá mais para responder erro: qualquer falha só
	// fecha o fluxo, e o EventSource reconecta.
	send := func() bool {
		st, err := s.timerState(ctx, db.New(s.entries.db), t.p)
		if err != nil {
			return false
		}
		data, err := json.Marshal(st)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: timer\ndata: %s\n\n", data); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if _, err := fmt.Fprint(w, "retry: 3000\n\n"); err != nil {
		return nil
	}
	if !send() {
		return nil
	}

	pings := time.NewTicker(ping)
	defer pings.Stop()
	deadline := time.NewTimer(maxStream)
	defer deadline.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-hubDone:
			return nil
		case <-deadline.C:
			return nil
		case <-pings.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil || rc.Flush() != nil {
				return nil
			}
		case <-changed:
			if !send() {
				return nil
			}
		}
	}
}
