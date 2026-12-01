// Comando worker roda os jobs em segundo plano do Timetrack.
//
// Por enquanto ele só mantém a conexão com o banco e registra um heartbeat.
// A fila River e os jobs reais (timer esquecido, envio de worklogs, sincronização
// do Outlook) chegam nos módulos M02, M09, M13 e M14.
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

	logger.Info("worker no ar", "tick", cfg.WorkerTick, "version", buildinfo.Version, "commit", buildinfo.Commit)

	ticker := time.NewTicker(cfg.WorkerTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			logger.Info("encerrando worker")
			return nil
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			if err := pool.Ping(pingCtx); err != nil {
				logger.Warn("banco indisponível", "err", err)
			} else {
				logger.Debug("heartbeat")
			}
			cancel()
		}
	}
}
