// Package telemetry liga traces e métricas OpenTelemetry na API e no worker.
//
// O envio segue as variáveis padrão do OpenTelemetry. Sem
// OTEL_EXPORTER_OTLP_ENDPOINT (ou o específico de traces ou de métricas), nada
// é exportado e os providers globais ficam no modo no-op, que não custa nada.
// No Azure Container Apps o agente OpenTelemetry gerenciado do ambiente
// preenche essas variáveis sozinho; localmente, `make up-obs` aponta para o
// Grafana LGTM do docker compose.
//
// Variáveis lidas (além das OTEL_EXPORTER_OTLP_* que o exportador já entende):
//
//	OTEL_SDK_DISABLED=true        desliga tudo
//	OTEL_TRACES_EXPORTER=none     desliga só os traces
//	OTEL_METRICS_EXPORTER=none    desliga só as métricas
//	OTEL_TRACES_SAMPLER_ARG=0.25  fração de traces novos amostrados (padrão 1)
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
)

// Options identifica o serviço nos traces e métricas.
type Options struct {
	Service string
	Version string
	Commit  string
	Env     string
}

// Shutdown envia o que ficou no buffer e encerra os exportadores.
type Shutdown func(context.Context) error

// Status diz o que ficou ligado, para o log de subida.
type Status struct {
	Traces  bool
	Metrics bool
}

// Start chama Setup com as variáveis de ambiente do processo, registra no log
// o que ficou ligado e devolve a função que esvazia o buffer na saída.
func Start(ctx context.Context, logger *slog.Logger, opts Options) (stop func(), err error) {
	shutdown, status, err := Setup(ctx, opts, os.Getenv)
	if err != nil {
		return nil, fmt.Errorf("opentelemetry: %w", err)
	}
	logger.Info("telemetria", "traces", status.Traces, "metrics", status.Metrics)
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdown(ctx); err != nil {
			logger.Warn("falha ao enviar a telemetria pendente", "err", err)
		}
	}, nil
}

// Setup configura os providers globais de traces e métricas e o propagador W3C
// (traceparent e baggage). Sempre devolve um Shutdown que pode ser chamado.
func Setup(ctx context.Context, opts Options, getenv func(string) string) (Shutdown, Status, error) {
	// O propagador vale mesmo sem exportador: assim o trace id que chega de
	// fora continua aparecendo nos logs.
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))

	noop := func(context.Context) error { return nil }
	if isTrue(getenv("OTEL_SDK_DISABLED")) {
		return noop, Status{}, nil
	}

	res, err := resource.Merge(resource.Default(), resource.NewWithAttributes(semconv.SchemaURL,
		semconv.ServiceName(opts.Service),
		semconv.ServiceVersion(opts.Version),
		semconv.DeploymentEnvironmentName(opts.Env),
		semconv.ServiceNamespace("timetrack"),
		semconv.VCSRefHeadRevision(opts.Commit),
	))
	if err != nil {
		return noop, Status{}, err
	}

	var (
		status    Status
		shutdowns []Shutdown
	)
	shutdownAll := func(ctx context.Context) error {
		var errs []error
		for i := len(shutdowns) - 1; i >= 0; i-- {
			errs = append(errs, shutdowns[i](ctx))
		}
		return errors.Join(errs...)
	}

	if enabled(getenv, "OTEL_TRACES_EXPORTER", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") {
		exp, err := otlptracehttp.New(ctx)
		if err != nil {
			return noop, Status{}, err
		}
		tp := sdktrace.NewTracerProvider(
			sdktrace.WithBatcher(exp),
			sdktrace.WithResource(res),
			sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(sampleRatio(getenv)))),
		)
		otel.SetTracerProvider(tp)
		shutdowns = append(shutdowns, tp.Shutdown)
		status.Traces = true
	}

	if enabled(getenv, "OTEL_METRICS_EXPORTER", "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT") {
		exp, err := otlpmetrichttp.New(ctx)
		if err != nil {
			_ = shutdownAll(ctx)
			return noop, Status{}, err
		}
		mp := sdkmetric.NewMeterProvider(
			sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exp, sdkmetric.WithInterval(30*time.Second))),
			sdkmetric.WithResource(res),
		)
		otel.SetMeterProvider(mp)
		shutdowns = append(shutdowns, mp.Shutdown)
		status.Metrics = true

		// Memória, GC e goroutines do processo.
		if err := runtime.Start(runtime.WithMeterProvider(mp)); err != nil {
			_ = shutdownAll(ctx)
			return noop, Status{}, err
		}
	}

	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		slog.Warn("opentelemetry", "err", err)
	}))
	return shutdownAll, status, nil
}

// enabled diz se um sinal deve ser exportado: precisa de um endpoint (geral ou
// do sinal) e não pode estar desligado com <sinal>_EXPORTER=none.
func enabled(getenv func(string) string, exporterKey, endpointKey string) bool {
	switch strings.ToLower(strings.TrimSpace(getenv(exporterKey))) {
	case "", "otlp":
	default:
		return false
	}
	return strings.TrimSpace(getenv("OTEL_EXPORTER_OTLP_ENDPOINT")) != "" ||
		strings.TrimSpace(getenv(endpointKey)) != ""
}

func sampleRatio(getenv func(string) string) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(getenv("OTEL_TRACES_SAMPLER_ARG")), 64)
	if err != nil || f < 0 || f > 1 {
		return 1
	}
	return f
}

func isTrue(s string) bool {
	b, _ := strconv.ParseBool(strings.TrimSpace(s))
	return b
}
