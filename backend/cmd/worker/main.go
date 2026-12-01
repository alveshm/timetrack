// Comando worker roda os jobs em segundo plano do Timetrack.
//
// Por enquanto ele só mantém a conexão com o banco e registra um heartbeat.
// A fila River e os jobs reais (timer esquecido, envio de worklogs, sincronização
// do Outlook) chegam nos módulos M02, M09, M13 e M14.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/alveshm/timetrack/backend/internal/buildinfo"
	"github.com/alveshm/timetrack/backend/internal/config"
	"github.com/alveshm/timetrack/backend/internal/database"
	"github.com/alveshm/timetrack/backend/internal/telemetry"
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

	stopTelemetry, err := telemetry.Start(ctx, logger, cfg.Telemetry("worker"))
	if err != nil {
		return err
	}
	defer stopTelemetry()

	openCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	pool, err := database.Open(openCtx, cfg.DatabaseURL)
	cancel()
	if err != nil {
		return err
	}
	defer pool.Close()

	// healthy vira false quando o banco para de responder, e a sonda de
	// liveness do contêiner reinicia o worker se isso durar.
	var healthy atomic.Bool
	healthy.Store(true)
	if cfg.HealthAddr != "" {
		srv := healthServer(cfg.HealthAddr, &healthy)
		go func() {
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("health check do worker parou", "err", err)
			}
		}()
		defer srv.Close()
	}

	logger.Info("worker no ar", "tick", cfg.WorkerTick, "health_addr", cfg.HealthAddr, "version", buildinfo.Version, "commit", buildinfo.Commit)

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
				healthy.Store(false)
				logger.Warn("banco indisponível", "err", err)
			} else {
				healthy.Store(true)
				logger.Debug("heartbeat")
			}
			cancel()
		}
	}
}

// healthServer responde GET /healthz com 204 enquanto o último heartbeat deu
// certo e 503 quando não deu.
func healthServer(addr string, healthy *atomic.Bool) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		if !healthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
}
