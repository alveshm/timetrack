package queue

import (
	"context"
	"log/slog"

	"github.com/riverqueue/river"
)

// HeartbeatArgs é o job periódico que só registra que a fila está andando.
type HeartbeatArgs struct{}

// Kind identifica o job na tabela river_job.
func (HeartbeatArgs) Kind() string { return "heartbeat" }

// HeartbeatWorker executa HeartbeatArgs.
type HeartbeatWorker struct {
	river.WorkerDefaults[HeartbeatArgs]
	Logger *slog.Logger
}

// Work registra o heartbeat no log.
func (w *HeartbeatWorker) Work(_ context.Context, job *river.Job[HeartbeatArgs]) error {
	if w.Logger != nil {
		w.Logger.Debug("heartbeat", "job_id", job.ID)
	}
	return nil
}
