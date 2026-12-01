package logx

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestAtLeast(t *testing.T) {
	var buf bytes.Buffer
	base := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	l := AtLeast(base, slog.LevelInfo).With("k", "v")

	l.Debug("escondido")
	l.Info("visivel")

	out := buf.String()
	if strings.Contains(out, "escondido") {
		t.Errorf("debug não deveria sair: %s", out)
	}
	if !strings.Contains(out, "visivel") || !strings.Contains(out, "k=v") {
		t.Errorf("info deveria sair com os atributos: %s", out)
	}
}
