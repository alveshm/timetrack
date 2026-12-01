package queue

import (
	"context"
	"log/slog"
	"time"
	// O fuso de cada pessoa vem do banco; a imagem do worker pode não ter
	// /usr/share/zoneinfo.
	_ "time/tzdata"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/timer"
)

// DefaultTimerForgottenAfter é o limite padrão do aviso de timer esquecido.
const DefaultTimerForgottenAfter = 4 * time.Hour

// WatchTimersArgs é o job periódico (a cada minuto) que cuida de timers
// esquecidos (M09):
//
//   - um trecho rodando há mais que o limite ganha forgotten_notified_at, e a
//     barra do timer avisa a pessoa (no navegador; pelo Teams na fase 3);
//   - um trecho que atravessou a meia-noite no fuso da pessoa é fechado na
//     meia-noite, e o timer fica pausado com auto_paused_at para ela revisar o
//     bloco.
type WatchTimersArgs struct{}

// Kind identifica o job na tabela river_job.
func (WatchTimersArgs) Kind() string { return "watch_timers" }

// TimerDB é o que o job precisa do banco. *pgxpool.Pool satisfaz.
type TimerDB interface {
	db.DBTX
	Begin(ctx context.Context) (pgx.Tx, error)
}

// WatchTimersWorker executa WatchTimersArgs.
type WatchTimersWorker struct {
	river.WorkerDefaults[WatchTimersArgs]
	DB     TimerDB
	Logger *slog.Logger
	// ForgottenAfter é o limite do aviso; zero usa DefaultTimerForgottenAfter.
	ForgottenAfter time.Duration
	// Now é o relógio (para testes); nil usa time.Now.
	Now func() time.Time
}

// Work passa por todos os trechos abertos.
func (w *WatchTimersWorker) Work(ctx context.Context, _ *river.Job[WatchTimersArgs]) error {
	now := time.Now()
	if w.Now != nil {
		now = w.Now()
	}
	limit := w.ForgottenAfter
	if limit <= 0 {
		limit = DefaultTimerForgottenAfter
	}
	logger := w.Logger
	if logger == nil {
		logger = slog.Default()
	}

	rows, err := db.New(w.DB).ListOpenTimers(ctx, now)
	if err != nil {
		return err
	}
	for _, r := range rows {
		loc, err := time.LoadLocation(r.Timezone)
		if err != nil {
			loc = time.UTC
		}
		p := timer.Person{UserID: r.UserID, OrganizationID: r.OrganizationID}

		if end := timer.EndOfDay(r.StartedAt, loc); !now.Before(end) {
			closed, err := w.autoPause(ctx, p, r.ID, end)
			if err != nil {
				return err
			}
			if closed {
				logger.InfoContext(ctx, "timer esquecido fechado no fim do dia", "user_id", r.UserID, "entry_id", r.ID, "ended_at", end)
			}
			continue
		}
		if now.Sub(r.StartedAt) >= limit && r.ForgottenNotifiedAt == nil {
			n, err := db.New(w.DB).MarkTimerForgotten(ctx, r.UserID)
			if err != nil {
				return err
			}
			if n > 0 {
				logger.InfoContext(ctx, "aviso de timer esquecido", "user_id", r.UserID, "entry_id", r.ID)
			}
		}
	}
	return nil
}

func (w *WatchTimersWorker) autoPause(ctx context.Context, p timer.Person, entryID uuid.UUID, end time.Time) (bool, error) {
	tx, err := w.DB.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	closed, err := timer.AutoPause(ctx, db.New(tx), p, entryID, end)
	if err != nil {
		return false, err
	}
	return closed, tx.Commit(ctx)
}
