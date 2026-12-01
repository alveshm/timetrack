package config

import (
	"log/slog"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPAddr != ":8080" || cfg.Env != "development" || cfg.LogLevel != slog.LevelInfo {
		t.Fatalf("padrões inesperados: %+v", cfg)
	}
	if cfg.ShutdownTimeout != 15*time.Second {
		t.Fatalf("ShutdownTimeout = %v", cfg.ShutdownTimeout)
	}
}

func TestLoadOverrides(t *testing.T) {
	cfg, err := load(env(map[string]string{
		"HTTP_ADDR":        ":9000",
		"LOG_LEVEL":        "debug",
		"SHUTDOWN_TIMEOUT": "5",
		"WORKER_TICK":      "250ms",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPAddr != ":9000" || cfg.LogLevel != slog.LevelDebug {
		t.Fatalf("overrides não aplicados: %+v", cfg)
	}
	if cfg.ShutdownTimeout != 5*time.Second || cfg.WorkerTick != 250*time.Millisecond {
		t.Fatalf("durações erradas: %+v", cfg)
	}
}

func TestLoadRejectsInvalidValues(t *testing.T) {
	cases := map[string]map[string]string{
		"nível":        {"LOG_LEVEL": "verbose"},
		"duração":      {"WORKER_TICK": "rápido"},
		"senha de dev": {"APP_ENV": "production"},
	}
	for name, e := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := load(env(e)); err == nil {
				t.Fatal("esperava erro")
			}
		})
	}
}
