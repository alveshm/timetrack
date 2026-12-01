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
	"github.com/alveshm/timetrack/backend/internal/jira"
)

// Envio de worklogs ao Jira (M13).
//
// O gatilho de time_entries deixa o lançamento pendente em external_links na
// mesma transação da mudança. DispatchWorklogs (a cada WorklogDispatchInterval)
// enfileira um SyncWorklog por pendente; SyncWorklog chama o Jira com a conta
// de quem lançou. Um lançamento tem no máximo um SyncWorklog na fila por vez,
// então duas mudanças seguidas não criam dois worklogs.

const (
	// DefaultWorklogDispatchInterval é o intervalo padrão entre as varreduras
	// de lançamentos pendentes: o tempo máximo até uma mudança sair para o Jira.
	DefaultWorklogDispatchInterval = 10 * time.Second
	// worklogMaxAttempts é quantas vezes a fila tenta um envio que falha por
	// motivo passageiro (Jira fora do ar, rede). Com o intervalo crescente do
	// River (tentativa^4 segundos), as 10 tentativas cobrem umas 7 horas.
	worklogMaxAttempts = 10
	// dispatchBatch é quantos pendentes cada varredura enfileira.
	dispatchBatch = 500
)

// SyncWorklogArgs leva ao Jira o estado atual de um lançamento.
type SyncWorklogArgs struct {
	EntryID uuid.UUID `json:"entry_id"`
}

// Kind identifica o job na tabela river_job.
func (SyncWorklogArgs) Kind() string { return "jira_sync_entry" }

// InsertOpts: um job por lançamento enquanto ele não terminou (esperando,
// rodando ou aguardando nova tentativa). Depois de terminado, uma mudança nova
// enfileira outro.
func (SyncWorklogArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		MaxAttempts: worklogMaxAttempts,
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

// SyncWorklogWorker executa SyncWorklogArgs.
type SyncWorklogWorker struct {
	river.WorkerDefaults[SyncWorklogArgs]
	Jira   *jira.Service
	Logger *slog.Logger
}

// Timeout cobre as esperas do cliente do Jira (limite por pessoa, Retry-After).
func (w *SyncWorklogWorker) Timeout(*river.Job[SyncWorklogArgs]) time.Duration {
	return 3 * time.Minute
}

// Work envia o lançamento. Falhas permanentes ficam gravadas em external_links
// e terminam o job; falhas passageiras voltam para a fila tentar de novo.
func (w *SyncWorklogWorker) Work(ctx context.Context, job *river.Job[SyncWorklogArgs]) error {
	if w.Jira == nil || !w.Jira.Enabled() {
		// Sem Jira no worker o despachante não enfileira; um job que sobrou
		// de antes fica para a próxima varredura com o Jira ligado.
		return nil
	}
	last := job.Attempt >= job.MaxAttempts
	res, err := w.Jira.SyncEntry(ctx, job.Args.EntryID, last)
	if err != nil {
		return err
	}
	if w.Logger != nil && res.Status == "synced" {
		w.Logger.DebugContext(ctx, "worklog enviado ao Jira", "entry_id", job.Args.EntryID)
	}
	return nil
}

// DispatchWorklogsArgs é o job periódico que enfileira os envios pendentes.
type DispatchWorklogsArgs struct{}

// Kind identifica o job na tabela river_job.
func (DispatchWorklogsArgs) Kind() string { return "dispatch_worklogs" }

// DispatchWorklogsWorker executa DispatchWorklogsArgs.
type DispatchWorklogsWorker struct {
	river.WorkerDefaults[DispatchWorklogsArgs]
	DB     TimerDB
	Jira   *jira.Service
	Logger *slog.Logger
}

// Work devolve à fila os envios parados por falta de conexão de quem já
// conectou de novo e enfileira um SyncWorklog por lançamento pendente.
func (w *DispatchWorklogsWorker) Work(ctx context.Context, _ *river.Job[DispatchWorklogsArgs]) error {
	if w.Jira == nil || !w.Jira.Enabled() {
		return nil
	}
	q := db.New(w.DB)
	requeued, err := q.RequeueReconnectedWorklogs(ctx)
	if err != nil {
		return err
	}
	ids, err := q.ListPendingWorklogEntries(ctx, dispatchBatch)
	if err != nil || len(ids) == 0 {
		return err
	}
	client, err := river.ClientFromContextSafely[pgx.Tx](ctx)
	if err != nil {
		return err
	}
	params := make([]river.InsertManyParams, len(ids))
	for i, id := range ids {
		params[i] = river.InsertManyParams{Args: SyncWorklogArgs{EntryID: id}}
	}
	res, err := client.InsertMany(ctx, params)
	if err != nil {
		return err
	}
	inserted := 0
	for _, r := range res {
		if !r.UniqueSkippedAsDuplicate {
			inserted++
		}
	}
	if w.Logger != nil && (inserted > 0 || requeued > 0) {
		w.Logger.DebugContext(ctx, "envios de worklog enfileirados", "jobs", inserted, "pending", len(ids), "requeued", requeued)
	}
	return nil
}
