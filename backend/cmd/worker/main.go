// Comando worker roda os jobs em segundo plano do Timetrack, pela fila River.
//
// Hoje só há o heartbeat periódico. Os jobs reais (timer esquecido, envio de
// worklogs, sincronização do Outlook) chegam nos módulos M09, M13 e M14 e são
// registrados em internal/queue.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/alveshm/timetrack/backend/internal/buildinfo"
	"github.com/alveshm/timetrack/backend/internal/config"
	"github.com/alveshm/timetrack/backend/internal/database"
	"github.com/alveshm/timetrack/backend/internal/queue"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "worker:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := cfg.NewLogger("worker")
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	openCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	pool, err := database.Open(openCtx, cfg.DatabaseURL)
	cancel()
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := database.RequireMigrated(ctx, pool, logger); err != nil {
		return err
	}

	client, err := queue.NewWorkerClient(pool, queue.Config{
		Logger:            logger,
		HeartbeatInterval: cfg.WorkerTick,
	})
	if err != nil {
		return err
	}
	if err := client.Start(ctx); err != nil {
		return fmt.Errorf("iniciar fila: %w", err)
	}
	logger.Info("worker no ar", "heartbeat", cfg.WorkerTick, "version", buildinfo.Version, "commit", buildinfo.Commit)

	<-ctx.Done()
	logger.Info("encerrando worker")

	// Espera os jobs em andamento terminarem, até o limite do shutdown.
	stopCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	return client.Stop(stopCtx)
}
