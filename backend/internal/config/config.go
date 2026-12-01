// Package config lê a configuração dos executáveis a partir de variáveis de ambiente.
package config

import (
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/alveshm/timetrack/backend/internal/buildinfo"
	"github.com/alveshm/timetrack/backend/internal/telemetry"
)

// Config reúne o que a API e o worker precisam para subir.
type Config struct {
	// Env é o nome do ambiente: development, staging ou production.
	Env string
	// HTTPAddr é o endereço em que a API escuta, por exemplo ":8080".
	HTTPAddr string
	// DatabaseURL é a URL de conexão do PostgreSQL.
	DatabaseURL string
	// LogLevel controla o nível dos logs: debug, info, warn ou error.
	LogLevel slog.Level
	// ShutdownTimeout é quanto tempo esperar requisições e jobs terminarem.
	ShutdownTimeout time.Duration
	// WorkerTick é o intervalo do job periódico de heartbeat do worker.
	WorkerTick time.Duration
	// TimerForgottenAfter é quanto um trecho do timer pode rodar antes de o
	// worker avisar a pessoa de que talvez ela tenha esquecido o timer.
	TimerForgottenAfter time.Duration
	// HealthAddr é onde o worker responde /healthz para a sonda do contêiner.
	// Vazio desliga.
	HealthAddr string
}

// Load lê a configuração do ambiente e aplica os valores padrão de desenvolvimento.
func Load() (Config, error) {
	return load(os.Getenv)
}

func load(getenv func(string) string) (Config, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}

	cfg := Config{
		Env:         get("APP_ENV", "development"),
		HTTPAddr:    get("HTTP_ADDR", ":8080"),
		DatabaseURL: get("DATABASE_URL", "postgres://timetrack:timetrack@localhost:5432/timetrack?sslmode=disable"),
		HealthAddr:  get("HEALTH_ADDR", ""),
	}

	var err error
	if cfg.LogLevel, err = parseLevel(get("LOG_LEVEL", "info")); err != nil {
		return Config{}, err
	}
	if cfg.ShutdownTimeout, err = parseDuration("SHUTDOWN_TIMEOUT", get("SHUTDOWN_TIMEOUT", "15s")); err != nil {
		return Config{}, err
	}
	if cfg.WorkerTick, err = parseDuration("WORKER_TICK", get("WORKER_TICK", "30s")); err != nil {
		return Config{}, err
	}
	if cfg.TimerForgottenAfter, err = parseDuration("TIMER_FORGOTTEN_AFTER", get("TIMER_FORGOTTEN_AFTER", "4h")); err != nil {
		return Config{}, err
	}
	if cfg.TimerForgottenAfter <= 0 {
		return Config{}, fmt.Errorf("TIMER_FORGOTTEN_AFTER precisa ser positivo")
	}
	if cfg.Env != "development" && strings.Contains(cfg.DatabaseURL, "timetrack:timetrack@") {
		return Config{}, fmt.Errorf("DATABASE_URL usa a senha de desenvolvimento em APP_ENV=%s", cfg.Env)
	}
	return cfg, nil
}

func parseLevel(s string) (slog.Level, error) {
	var l slog.Level
	if err := l.UnmarshalText([]byte(s)); err != nil {
		return 0, fmt.Errorf("LOG_LEVEL inválido %q: %w", s, err)
	}
	return l, nil
}

func parseDuration(key, s string) (time.Duration, error) {
	if n, err := strconv.Atoi(s); err == nil {
		return time.Duration(n) * time.Second, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%s inválido %q: %w", key, s, err)
	}
	return d, nil
}

// NewLogger cria o logger padrão dos executáveis: texto em desenvolvimento e
// JSON nos outros ambientes, com trace_id e span_id quando há um span ativo.
func (c Config) NewLogger(service string) *slog.Logger {
	var h slog.Handler
	opts := &slog.HandlerOptions{Level: c.LogLevel}
	if c.Env == "development" {
		h = slog.NewTextHandler(os.Stdout, opts)
	} else {
		h = slog.NewJSONHandler(os.Stdout, opts)
	}
	return slog.New(telemetry.LogHandler(h)).With("service", service, "env", c.Env)
}

// Telemetry devolve a identificação do serviço para o OpenTelemetry.
func (c Config) Telemetry(service string) telemetry.Options {
	return telemetry.Options{
		Service: "timetrack-" + service,
		Version: buildinfo.Version,
		Commit:  buildinfo.Commit,
		Env:     c.Env,
	}
}
