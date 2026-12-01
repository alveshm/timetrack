// Comando migrate aplica e desfaz as migrações do banco.
//
//	migrate up       aplica tudo que falta (tabelas do River e do Timetrack)
//	migrate down     desfaz a última migração do Timetrack
//	migrate reset    desfaz todas, inclusive as do River (apaga os dados!)
//	migrate status   lista as migrações do Timetrack e o que já foi aplicado
//
// Em produção roda como etapa do deploy, antes da nova versão da API (M03).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/alveshm/timetrack/backend/internal/config"
	"github.com/alveshm/timetrack/backend/internal/database"
)

const usage = "uso: migrate up | down | reset | status"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "migrate:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 1 {
		return errors.New(usage)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := cfg.NewLogger("migrate")
	slog.SetDefault(logger)

	if args[0] == "reset" && cfg.Env != "development" {
		return fmt.Errorf("reset só é permitido com APP_ENV=development (atual: %s)", cfg.Env)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	openCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	pool, err := database.Open(openCtx, cfg.DatabaseURL)
	cancel()
	if err != nil {
		return err
	}
	defer pool.Close()

	m, err := database.NewMigrator(pool, logger)
	if err != nil {
		return err
	}
	defer m.Close()

	switch args[0] {
	case "up":
		return m.Up(ctx)
	case "down":
		return m.Down(ctx)
	case "reset":
		return m.Reset(ctx)
	case "status":
		list, err := m.Status(ctx)
		if err != nil {
			return err
		}
		for _, s := range list {
			state := "pendente"
			if s.Applied {
				state = "aplicada"
			}
			fmt.Printf("%05d  %-9s %s\n", s.Version, state, s.File)
		}
		return nil
	default:
		return errors.New(usage)
	}
}
