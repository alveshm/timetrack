package queue

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/outlook"
)

// Leitura das agendas do Outlook (M14).
//
// O webhook do Graph (na API), o botão "Sincronizar agora" e a conexão nova
// só marcam outlook_calendars.sync_requested_at. DispatchOutlookSyncs (a cada
// OutlookDispatchInterval) enfileira um SyncOutlookCalendar por agenda pedida
// ou sem leitura há mais de OUTLOOK_SYNC_INTERVAL; SyncOutlookCalendar lê o
// delta do Graph com a conta da pessoa. Uma agenda tem no máximo uma leitura
// na fila por vez.

const (
	// DefaultOutlookDispatchInterval é o tempo máximo entre a notificação do
	// Graph e a leitura da agenda.
	DefaultOutlookDispatchInterval = 15 * time.Second
	outlookSyncMaxAttempts         = 3
	outlookDispatchBatch           = 500
)

// SyncOutlookCalendarArgs lê as mudanças da agenda de uma pessoa.
type SyncOutlookCalendarArgs struct {
	UserID uuid.UUID `json:"user_id"`
}

// Kind identifica o job na tabela river_job.
func (SyncOutlookCalendarArgs) Kind() string { return "outlook_sync_calendar" }

// InsertOpts: uma leitura por pessoa enquanto a anterior não terminou.
func (SyncOutlookCalendarArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		MaxAttempts: outlookSyncMaxAttempts,
		UniqueOpts: river.UniqueOpts{
			ByArgs: true,
			ByState: []rivertype.JobState{
				rivertype.JobStateAvailable,
				rivertype.JobStatePending,
				rivertype.JobStateRetryable,
				rivertype.JobStateRunning,
				rivertype.JobStateScheduled,
			},
		},
	}
}

// SyncOutlookCalendarWorker executa SyncOutlookCalendarArgs.
type SyncOutlookCalendarWorker struct {
	river.WorkerDefaults[SyncOutlookCalendarArgs]
	Outlook *outlook.Service
	Logger  *slog.Logger
}

// Timeout cobre várias páginas do delta e as esperas de Retry-After.
func (w *SyncOutlookCalendarWorker) Timeout(*river.Job[SyncOutlookCalendarArgs]) time.Duration {
	return 3 * time.Minute
}

// Work lê a agenda. O erro fica gravado em outlook_calendars (a tela mostra)
// e volta para a fila tentar de novo.
func (w *SyncOutlookCalendarWorker) Work(ctx context.Context, job *river.Job[SyncOutlookCalendarArgs]) error {
	if w.Outlook == nil || !w.Outlook.Enabled() {
		return nil
	}
	res, err := w.Outlook.SyncUser(ctx, job.Args.UserID)
	if err != nil {
		return err
	}
	if w.Logger != nil && !res.Skipped {
		w.Logger.DebugContext(ctx, "agenda do outlook lida", "user_id", job.Args.UserID,
			"full", res.Full, "upserts", res.Upserts, "removed", res.Removed)
	}
	return nil
}

// DispatchOutlookSyncsArgs é o job periódico que enfileira as leituras.
type DispatchOutlookSyncsArgs struct{}

// Kind identifica o job na tabela river_job.
func (DispatchOutlookSyncsArgs) Kind() string { return "dispatch_outlook_syncs" }

// DispatchOutlookSyncsWorker executa DispatchOutlookSyncsArgs.
type DispatchOutlookSyncsWorker struct {
	river.WorkerDefaults[DispatchOutlookSyncsArgs]
	DB      TimerDB
	Outlook *outlook.Service
	Logger  *slog.Logger
	// Now troca o relógio (testes).
	Now func() time.Time
}

// Work enfileira uma leitura por agenda pedida ou atrasada.
func (w *DispatchOutlookSyncsWorker) Work(ctx context.Context, _ *river.Job[DispatchOutlookSyncsArgs]) error {
	if w.Outlook == nil || !w.Outlook.Enabled() {
		return nil
	}
	now := time.Now
	if w.Now != nil {
		now = w.Now
	}
	ids, err := db.New(w.DB).ListOutlookCalendarsToSync(ctx, db.ListOutlookCalendarsToSyncParams{
		StaleBefore: now().Add(-w.Outlook.SyncInterval()),
		MaxRows:     outlookDispatchBatch,
	})
	if err != nil || len(ids) == 0 {
		return err
	}
	client, err := river.ClientFromContextSafely[pgx.Tx](ctx)
	if err != nil {
		return err
	}
	params := make([]river.InsertManyParams, len(ids))
	for i, id := range ids {
		params[i] = river.InsertManyParams{Args: SyncOutlookCalendarArgs{UserID: id}}
	}
	_, err = client.InsertMany(ctx, params)
	return err
}
