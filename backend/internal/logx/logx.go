// Package logx tem utilitários pequenos para log/slog.
package logx

import (
	"context"
	"log/slog"
)

// AtLeast devolve um logger que só registra a partir de min, além do nível que o
// próprio logger já filtra. Serve para bibliotecas falantes, como o River, que
// registram muito em debug.
func AtLeast(logger *slog.Logger, min slog.Level) *slog.Logger {
	return slog.New(minLevel{Handler: logger.Handler(), min: min})
}

type minLevel struct {
	slog.Handler
	min slog.Level
}

func (h minLevel) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= h.min && h.Handler.Enabled(ctx, l)
}

func (h minLevel) WithAttrs(attrs []slog.Attr) slog.Handler {
	return minLevel{Handler: h.Handler.WithAttrs(attrs), min: h.min}
}

func (h minLevel) WithGroup(name string) slog.Handler {
	return minLevel{Handler: h.Handler.WithGroup(name), min: h.min}
}
