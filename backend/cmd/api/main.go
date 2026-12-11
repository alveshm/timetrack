// Comando api serve a API HTTP do Timetrack.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/alveshm/timetrack/backend/internal/api"
	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/buildinfo"
	"github.com/alveshm/timetrack/backend/internal/config"
	"github.com/alveshm/timetrack/backend/internal/database"
	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/httpserver"
	"github.com/alveshm/timetrack/backend/internal/jira"
	"github.com/alveshm/timetrack/backend/internal/outlook"
	"github.com/alveshm/timetrack/backend/internal/telemetry"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "api:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	authCfg, err := config.LoadAuth(cfg.Env)
	if err != nil {
		return err
	}
	jiraCfg, err := config.LoadJira(authCfg.PublicURL)
	if err != nil {
		return err
	}
	outlookCfg, err := config.LoadOutlook(authCfg.PublicURL)
	if err != nil {
		return err
	}
	logger := cfg.NewLogger("api")
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	stopTelemetry, err := telemetry.Start(ctx, logger, cfg.Telemetry("api"))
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

	jiraSvc, err := jira.NewService(jiraCfg, pool, logger)
	if err != nil {
		return err
	}

	outlookSvc, err := outlook.NewService(outlookCfg, pool, logger)
	if err != nil {
		return err
	}

	// O hub do timer escuta o Postgres e alimenta GET /timer/events. Ele para
	// quando o servidor começa a encerrar, fechando os fluxos abertos para o
	// Shutdown não esperar por eles.
	timerHub := api.NewTimerHub(pool.Config().ConnConfig, logger)
	hubCtx, stopHub := context.WithCancel(context.Background())
	defer stopHub()
	go timerHub.Run(hubCtx)

	srv := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: httpserver.New(logger,
			api.NewServer(pool, db.New(pool), cfg.Env == "development",
				api.WithTimeEntries(pool, nil), api.WithTimer(timerHub), api.WithOutlook(outlookSvc)).WithJira(jiraSvc),
			auth.New(authCfg, pool, logger),
			jiraSvc, outlookSvc),
		ReadHeaderTimeout: 10 * time.Second,
	}
	srv.RegisterOnShutdown(stopHub)

	errCh := make(chan error, 1)
	go func() {
		logger.Info("api no ar", "addr", cfg.HTTPAddr, "password_login", authCfg.PasswordLogin, "signup", authCfg.SignupEnabled, "microsoft_login", authCfg.MicrosoftLogin(), "jira", jiraCfg.Enabled, "outlook", outlookCfg.Enabled, "version", buildinfo.Version, "commit", buildinfo.Commit)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		logger.Info("encerrando api")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
