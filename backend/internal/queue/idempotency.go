package queue

import (
	"context"
	"log/slog"

	"github.com/riverqueue/river"

	"github.com/alveshm/timetrack/backend/internal/db"
)

// CleanupIdempotencyKeysArgs é o job periódico que apaga as chaves de
// idempotência com mais de 24 h (M06). A API já ignora as vencidas; isto só
// limpa a tabela.
type CleanupIdempotencyKeysArgs struct{}

// Kind identifica o job na tabela river_job.
func (CleanupIdempotencyKeysArgs) Kind() string { return "cleanup_idempotency_keys" }

// CleanupIdempotencyKeysWorker executa CleanupIdempotencyKeysArgs.
type CleanupIdempotencyKeysWorker struct {
	river.WorkerDefaults[CleanupIdempotencyKeysArgs]
	DB     db.DBTX
	Logger *slog.Logger
}

// Work apaga as chaves vencidas.
func (w *CleanupIdempotencyKeysWorker) Work(ctx context.Context, _ *river.Job[CleanupIdempotencyKeysArgs]) error {
	n, err := db.New(w.DB).DeleteExpiredIdempotencyKeys(ctx)
	if err != nil {
		return err
	}
	if w.Logger != nil && n > 0 {
		w.Logger.InfoContext(ctx, "chaves de idempotência vencidas apagadas", "keys", n)
	}
	return nil
}
