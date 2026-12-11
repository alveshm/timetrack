// Comando worker roda os jobs em segundo plano do Timetrack, pela fila River.
//
// Os jobs ficam em internal/queue: heartbeat, limpezas, timer esquecido (M09),
// envio de worklogs ao Jira (M13) e leitura das agendas do Outlook (M14).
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

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alveshm/timetrack/backend/internal/buildinfo"
	"github.com/alveshm/timetrack/backend/internal/config"
	"github.com/alveshm/timetrack/backend/internal/database"
	"github.com/alveshm/timetrack/backend/internal/jira"
	"github.com/alveshm/timetrack/backend/internal/outlook"
	"github.com/alveshm/timetrack/backend/internal/queue"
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
	// O worker envia os worklogs com a conta de cada pessoa: precisa das mesmas
	// JIRA_* e TOKEN_ENCRYPTION_KEY da API. O PUBLIC_URL só serve ao callback
	// do OAuth, que é da API.
	jiraCfg, err := config.LoadJira(os.Getenv("PUBLIC_URL"))
	if err != nil {
		return err
	}
	// O worker lê as agendas com a conta de cada pessoa e assina o webhook do
	// Graph: precisa das mesmas OUTLOOK_* (ou ENTRA_*), TOKEN_ENCRYPTION_KEY e
	// PUBLIC_URL da API.
	outlookCfg, err := config.LoadOutlook(os.Getenv("PUBLIC_URL"))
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

	if err := database.RequireMigrated(ctx, pool, logger); err != nil {
		return err
	}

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
	go watchDatabase(ctx, pool, cfg.WorkerTick, &healthy, logger)

	jiraSvc, err := jira.NewService(jiraCfg, pool, logger)
	if err != nil {
		return err
	}
	outlookSvc, err := outlook.NewService(outlookCfg, pool, logger)
	if err != nil {
		return err
	}

	client, err := queue.NewWorkerClient(pool, queue.Config{
		Logger:              logger,
		HeartbeatInterval:   cfg.WorkerTick,
		TimerForgottenAfter: cfg.TimerForgottenAfter,
		Jira:                jiraSvc,
		Outlook:             outlookSvc,
	})
	if err != nil {
		return err
	}
	if err := client.Start(ctx); err != nil {
		return fmt.Errorf("iniciar fila: %w", err)
	}
	logger.Info("worker no ar", "heartbeat", cfg.WorkerTick, "jira", jiraCfg.Enabled, "outlook", outlookCfg.Enabled, "outlook_webhook", outlookCfg.WebhookURL != "", "health_addr", cfg.HealthAddr, "version", buildinfo.Version, "commit", buildinfo.Commit)

	<-ctx.Done()
	logger.Info("encerrando worker")

	// Espera os jobs em andamento terminarem, até o limite do shutdown.
	stopCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	return client.Stop(stopCtx)
}

// watchDatabase pinga o banco a cada intervalo e atualiza healthy.
func watchDatabase(ctx context.Context, pool *pgxpool.Pool, every time.Duration, healthy *atomic.Bool, logger *slog.Logger) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			err := pool.Ping(pingCtx)
			cancel()
			if err != nil && ctx.Err() == nil {
				healthy.Store(false)
				logger.Warn("banco indisponível", "err", err)
			} else {
				healthy.Store(true)
			}
		}
	}
}

// healthServer responde GET /healthz com 204 enquanto o último ping ao banco deu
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
