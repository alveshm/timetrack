package queue

import (
	"context"
	"log/slog"

	"github.com/riverqueue/river"

	"github.com/alveshm/timetrack/backend/internal/db"
)

// CleanupSessionsArgs é o job periódico que apaga sessões e pedidos de login
// vencidos (M04), e pedidos de conexão com integrações vencidos (M05). Sessões vencidas já não valem; isto só limpa a tabela.
type CleanupSessionsArgs struct{}

// Kind identifica o job na tabela river_job.
func (CleanupSessionsArgs) Kind() string { return "cleanup_sessions" }

// CleanupSessionsWorker executa CleanupSessionsArgs.
type CleanupSessionsWorker struct {
	river.WorkerDefaults[CleanupSessionsArgs]
	DB     db.DBTX
	Logger *slog.Logger
}

// Work apaga o que venceu.
func (w *CleanupSessionsWorker) Work(ctx context.Context, _ *river.Job[CleanupSessionsArgs]) error {
	q := db.New(w.DB)
	sessions, err := q.DeleteExpiredSessions(ctx)
	if err != nil {
		return err
	}
	logins, err := q.DeleteExpiredLoginRequests(ctx)
	if err != nil {
		return err
	}
	oauth, err := q.DeleteExpiredOAuthRequests(ctx)
	if err != nil {
		return err
	}
	if w.Logger != nil && sessions+logins+oauth > 0 {
		w.Logger.InfoContext(ctx, "sessões vencidas apagadas", "sessions", sessions, "login_requests", logins, "oauth_requests", oauth)
	}
	return nil
}
