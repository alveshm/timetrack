// Package queue configura a fila de jobs (River, https://riverqueue.com) sobre o
// mesmo PostgreSQL da aplicação.
//
// Enfileirar um job na mesma transação que grava os dados garante que o job só
// existe se os dados existirem (padrão outbox). Por isso a fila mora no Postgres
// e não num broker separado.
//
// Para criar um job novo: defina os argumentos (um tipo com Kind()), o worker
// (river.WorkerDefaults + Work) e registre o worker em registerWorkers.
package queue

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/alveshm/timetrack/backend/internal/jira"
	"github.com/alveshm/timetrack/backend/internal/logx"
	"github.com/alveshm/timetrack/backend/internal/outlook"
)

// Client é o cliente River usado pela API (só enfileira) e pelo worker (executa).
type Client = river.Client[pgx.Tx]

// Config ajusta o cliente que executa jobs.
type Config struct {
	Logger *slog.Logger
	// HeartbeatInterval é o intervalo do job periódico que mostra que a fila anda.
	HeartbeatInterval time.Duration
	// TimerForgottenAfter é quanto um trecho do timer roda antes do aviso de
	// timer esquecido (padrão 4 h).
	TimerForgottenAfter time.Duration
	// MaxWorkers é quantos jobs rodam ao mesmo tempo na fila padrão.
	MaxWorkers int
	// Jira envia os worklogs (M13). Nil ou desligado: nada é enviado e os
	// lançamentos ficam pendentes.
	Jira *jira.Service
	// WorklogDispatchInterval é o intervalo entre as varreduras de envios
	// pendentes (padrão DefaultWorklogDispatchInterval).
	WorklogDispatchInterval time.Duration
	// Outlook lê as agendas (M14). Nil ou desligado: nenhuma agenda é lida.
	Outlook *outlook.Service
	// OutlookDispatchInterval é o intervalo entre as varreduras de agendas a
	// ler (padrão DefaultOutlookDispatchInterval).
	OutlookDispatchInterval time.Duration
}

// NewWorkerClient cria o cliente que executa os jobs. Chame Start para começar e
// Stop para terminar os jobs em andamento antes de sair.
func NewWorkerClient(pool *pgxpool.Pool, cfg Config) (*Client, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.MaxWorkers <= 0 {
		cfg.MaxWorkers = 10
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = time.Minute
	}
	if cfg.WorklogDispatchInterval <= 0 {
		cfg.WorklogDispatchInterval = DefaultWorklogDispatchInterval
	}
	if cfg.OutlookDispatchInterval <= 0 {
		cfg.OutlookDispatchInterval = DefaultOutlookDispatchInterval
	}

	workers := river.NewWorkers()
	if err := registerWorkers(workers, pool, cfg.Logger, cfg.TimerForgottenAfter, cfg.Jira, cfg.Outlook); err != nil {
		return nil, err
	}

	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		// O River registra muito em debug e info (contagens a cada 5 s); só avisos e
		// erros dele interessam. Falhas de job saem pelo errorHandler.
		Logger: logx.AtLeast(cfg.Logger, slog.LevelWarn),
		Queues: map[string]river.QueueConfig{
			river.QueueDefault: {MaxWorkers: cfg.MaxWorkers},
		},
		Workers: workers,
		PeriodicJobs: []*river.PeriodicJob{
			river.NewPeriodicJob(
				river.PeriodicInterval(cfg.HeartbeatInterval),
				func() (river.JobArgs, *river.InsertOpts) { return HeartbeatArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: true},
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(time.Hour),
				func() (river.JobArgs, *river.InsertOpts) { return CleanupSessionsArgs{}, nil },
				nil,
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(time.Hour),
				func() (river.JobArgs, *river.InsertOpts) { return CleanupIdempotencyKeysArgs{}, nil },
				nil,
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(time.Minute),
				func() (river.JobArgs, *river.InsertOpts) { return WatchTimersArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: true},
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(cfg.WorklogDispatchInterval),
				func() (river.JobArgs, *river.InsertOpts) { return DispatchWorklogsArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: true},
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(cfg.OutlookDispatchInterval),
				func() (river.JobArgs, *river.InsertOpts) { return DispatchOutlookSyncsArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: true},
			),
		},
		ErrorHandler: &errorHandler{logger: cfg.Logger},
	})
	if err != nil {
		return nil, fmt.Errorf("criar cliente River: %w", err)
	}
	return client, nil
}

// NewInsertClient cria um cliente que só enfileira jobs, para a API. Ele conhece
// os workers para validar os tipos de job, mas não executa nada.
func NewInsertClient(pool *pgxpool.Pool, logger *slog.Logger) (*Client, error) {
	if logger == nil {
		logger = slog.Default()
	}
	workers := river.NewWorkers()
	if err := registerWorkers(workers, pool, logger, 0, nil, nil); err != nil {
		return nil, err
	}
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Logger:  logx.AtLeast(logger, slog.LevelWarn),
		Workers: workers,
	})
	if err != nil {
		return nil, fmt.Errorf("criar cliente River: %w", err)
	}
	return client, nil
}

// registerWorkers registra todos os workers da aplicação. Os módulos seguintes
// adicionam os seus aqui (limpeza de sessões no M04, chaves de idempotência no M06, timer esquecido no M09, worklogs no M13, Outlook no M14).
func registerWorkers(workers *river.Workers, pool *pgxpool.Pool, logger *slog.Logger, timerForgottenAfter time.Duration, jiraSvc *jira.Service, outlookSvc *outlook.Service) error {
	if err := river.AddWorkerSafely(workers, &HeartbeatWorker{Logger: logger}); err != nil {
		return err
	}
	if err := river.AddWorkerSafely(workers, &CleanupSessionsWorker{DB: pool, Logger: logger}); err != nil {
		return err
	}
	if err := river.AddWorkerSafely(workers, &CleanupIdempotencyKeysWorker{DB: pool, Logger: logger}); err != nil {
		return err
	}
	if err := river.AddWorkerSafely(workers, &WatchTimersWorker{DB: pool, Logger: logger, ForgottenAfter: timerForgottenAfter}); err != nil {
		return err
	}
	if err := river.AddWorkerSafely(workers, &DispatchWorklogsWorker{DB: pool, Jira: jiraSvc, Logger: logger}); err != nil {
		return err
	}
	if err := river.AddWorkerSafely(workers, &SyncWorklogWorker{Jira: jiraSvc, Logger: logger}); err != nil {
		return err
	}
	if err := river.AddWorkerSafely(workers, &DispatchOutlookSyncsWorker{DB: pool, Outlook: outlookSvc, Logger: logger}); err != nil {
		return err
	}
	return river.AddWorkerSafely(workers, &SyncOutlookCalendarWorker{Outlook: outlookSvc, Logger: logger})
}
