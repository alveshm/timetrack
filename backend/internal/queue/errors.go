package queue

import (
	"context"
	"log/slog"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// errorHandler registra no log os jobs que falharam. O River já tenta de novo
// com backoff; aqui só deixamos a falha visível.
type errorHandler struct {
	logger *slog.Logger
}

func (h *errorHandler) HandleError(ctx context.Context, job *rivertype.JobRow, err error) *river.ErrorHandlerResult {
	h.logger.WarnContext(ctx, "job falhou", "kind", job.Kind, "job_id", job.ID, "tentativa", job.Attempt, "err", err)
	return nil
}

func (h *errorHandler) HandlePanic(ctx context.Context, job *rivertype.JobRow, panicVal any, trace string) *river.ErrorHandlerResult {
	h.logger.ErrorContext(ctx, "job entrou em pânico", "kind", job.Kind, "job_id", job.ID, "panic", panicVal, "trace", trace)
	return nil
}
