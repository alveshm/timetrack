// Package timer tem as regras do timer de play e pause (M09), usadas pela API
// (play, pause, parar) e pelo worker (timer esquecido).
//
// O timer não guarda tempo próprio: cada trecho entre play e pause é um
// lançamento em time_entries com source = 'timer', aberto (ended_at vazio)
// enquanto roda. A tabela timers guarda a issue em que o timer está pausado e
// o início da sessão. Toda função aqui recebe as queries de uma transação e
// começa travando o timer da pessoa (LockTimer), para duas abas ou a API e o
// worker não se atropelarem.
package timer

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alveshm/timetrack/backend/internal/db"
)

// MinSegment é o menor trecho guardado. O Jira não aceita worklog menor que
// 1 minuto, então trechos mais curtos são descartados ao pausar.
const MinSegment = time.Minute

// Target é onde o tempo vai: uma issue do Jira (id interno do Jira) ou uma
// atividade interna, nunca os dois.
type Target struct {
	JiraIssueID *string
	ActivityID  *uuid.UUID
}

// Same diz se dois alvos são a mesma issue ou atividade.
func (t Target) Same(o Target) bool {
	switch {
	case t.JiraIssueID != nil && o.JiraIssueID != nil:
		return *t.JiraIssueID == *o.JiraIssueID
	case t.ActivityID != nil && o.ActivityID != nil:
		return *t.ActivityID == *o.ActivityID
	}
	return false
}

func targetOf(e db.TimeEntry) Target {
	return Target{JiraIssueID: e.JiraIssueID, ActivityID: e.ActivityID}
}

// Person é a dona do timer.
type Person struct {
	UserID         uuid.UUID
	OrganizationID uuid.UUID
}

// Result conta o que uma operação fez com o trecho que estava rodando.
type Result struct {
	// Discarded é verdadeiro quando o trecho fechado tinha menos de
	// MinSegment e foi descartado.
	Discarded bool
}

// ErrNothingToResume é o play sem issue quando não há timer pausado.
var ErrNothingToResume = errors.New("não há timer pausado para retomar")

// Lock trava o timer da pessoa até o fim da transação.
func Lock(ctx context.Context, q *db.Queries, userID uuid.UUID) error {
	return q.LockTimer(ctx, userID.String())
}

// Start dá play. Com target nil, retoma a issue do timer pausado. Se outra
// issue estiver rodando, fecha aquele trecho em now e abre um novo; se a mesma
// issue já estiver rodando, não muda nada (nem a descrição). description vale
// para o trecho novo; nil mantém a do timer pausado na mesma issue.
//
// Erros do banco voltam como vieram: a violação de time_entries_no_overlap
// significa que a pessoa tem um lançamento em now ou depois.
func Start(ctx context.Context, q *db.Queries, p Person, target *Target, description *string, now time.Time) (Result, error) {
	var res Result
	if err := Lock(ctx, q, p.UserID); err != nil {
		return res, err
	}
	now = now.UTC().Truncate(time.Second)

	saved, err := q.GetTimer(ctx, p.UserID)
	hasSaved := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return res, err
	}
	if target == nil {
		if !hasSaved {
			return res, ErrNothingToResume
		}
		target = &Target{JiraIssueID: saved.JiraIssueID, ActivityID: saved.ActivityID}
	}

	open, err := q.GetOpenTimer(ctx, p.UserID)
	hasOpen := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return res, err
	}
	if hasOpen && targetOf(open).Same(*target) {
		// Play na issue que já está rodando (outra aba, clique duplo).
		return res, nil
	}
	if hasOpen {
		if res.Discarded, err = closeSegment(ctx, q, open, now); err != nil {
			return res, err
		}
	}

	desc := ""
	sessionStart := now
	if hasSaved && (Target{saved.JiraIssueID, saved.ActivityID}).Same(*target) {
		// Retomar a mesma issue continua a sessão e a descrição.
		sessionStart = saved.SessionStartedAt
		desc = saved.Description
	}
	if description != nil {
		desc = *description
	}

	if _, err := q.CreateTimeEntry(ctx, db.CreateTimeEntryParams{
		OrganizationID: p.OrganizationID,
		UserID:         p.UserID,
		JiraIssueID:    target.JiraIssueID,
		ActivityID:     target.ActivityID,
		StartedAt:      now,
		Description:    desc,
		Source:         "timer",
	}); err != nil {
		return res, err
	}
	_, err = q.UpsertTimer(ctx, db.UpsertTimerParams{
		UserID:           p.UserID,
		OrganizationID:   p.OrganizationID,
		JiraIssueID:      target.JiraIssueID,
		ActivityID:       target.ActivityID,
		Description:      desc,
		SessionStartedAt: sessionStart,
	})
	return res, err
}

// Pause fecha o trecho aberto em now e deixa a issue na barra. Sem trecho
// aberto, não muda nada.
func Pause(ctx context.Context, q *db.Queries, p Person, now time.Time) (Result, error) {
	var res Result
	if err := Lock(ctx, q, p.UserID); err != nil {
		return res, err
	}
	open, err := q.GetOpenTimer(ctx, p.UserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return res, nil
	}
	if err != nil {
		return res, err
	}
	if res.Discarded, err = closeSegment(ctx, q, open, now.UTC().Truncate(time.Second)); err != nil {
		return res, err
	}
	return res, keepPaused(ctx, q, p, open)
}

// Stop fecha o trecho aberto, se houver, e limpa o timer.
func Stop(ctx context.Context, q *db.Queries, p Person, now time.Time) (Result, error) {
	var res Result
	if err := Lock(ctx, q, p.UserID); err != nil {
		return res, err
	}
	open, err := q.GetOpenTimer(ctx, p.UserID)
	switch {
	case err == nil:
		if res.Discarded, err = closeSegment(ctx, q, open, now.UTC().Truncate(time.Second)); err != nil {
			return res, err
		}
	case !errors.Is(err, pgx.ErrNoRows):
		return res, err
	}
	return res, q.DeleteTimer(ctx, p.UserID)
}

// AutoPause fecha o trecho entryID em end, se ele ainda estiver aberto, e
// marca o timer como pausado pelo sistema. É o que o job faz com um timer
// esquecido no fim do dia. Devolve false se o trecho já tinha sido fechado.
func AutoPause(ctx context.Context, q *db.Queries, p Person, entryID uuid.UUID, end time.Time) (bool, error) {
	if err := Lock(ctx, q, p.UserID); err != nil {
		return false, err
	}
	open, err := q.GetOpenTimer(ctx, p.UserID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && open.ID != entryID) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := closeSegment(ctx, q, open, end.UTC().Truncate(time.Second)); err != nil {
		return false, err
	}
	if err := keepPaused(ctx, q, p, open); err != nil {
		return false, err
	}
	_, err = q.MarkTimerAutoPaused(ctx, p.UserID)
	return true, err
}

// closeSegment fecha o trecho em end, ou o descarta se ficou curto demais.
func closeSegment(ctx context.Context, q *db.Queries, open db.TimeEntry, end time.Time) (discarded bool, err error) {
	if end.Sub(open.StartedAt) < MinSegment {
		_, err := q.SoftDeleteTimeEntry(ctx, db.SoftDeleteTimeEntryParams{ID: open.ID, UserID: open.UserID})
		return true, err
	}
	_, err = q.StopTimer(ctx, db.StopTimerParams{ID: open.ID, UserID: open.UserID, EndedAt: end})
	return false, err
}

// keepPaused grava o alvo do trecho que acabou de fechar como timer pausado. O
// trecho pode ter trocado de issue por PATCH enquanto rodava; vale a do trecho.
func keepPaused(ctx context.Context, q *db.Queries, p Person, closed db.TimeEntry) error {
	t := targetOf(closed)
	sessionStart := closed.StartedAt
	if saved, err := q.GetTimer(ctx, p.UserID); err == nil {
		if (Target{saved.JiraIssueID, saved.ActivityID}).Same(t) && saved.SessionStartedAt.Before(sessionStart) {
			sessionStart = saved.SessionStartedAt
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	_, err := q.UpsertTimer(ctx, db.UpsertTimerParams{
		UserID:           p.UserID,
		OrganizationID:   p.OrganizationID,
		JiraIssueID:      t.JiraIssueID,
		ActivityID:       t.ActivityID,
		Description:      closed.Description,
		SessionStartedAt: sessionStart,
	})
	return err
}

// EndOfDay é a meia-noite (no fuso loc) do dia em que start caiu.
func EndOfDay(start time.Time, loc *time.Location) time.Time {
	l := start.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day()+1, 0, 0, 0, 0, loc)
}
