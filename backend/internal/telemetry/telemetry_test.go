package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"

	"go.opentelemetry.io/otel/trace"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestEnabled(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"sem endpoint", nil, false},
		{"endpoint geral", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://x:4318"}, true},
		{"endpoint do sinal", map[string]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://x:4318/v1/traces"}, true},
		{"desligado", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://x:4318", "OTEL_TRACES_EXPORTER": "none"}, false},
		{"endpoint vazio", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "  "}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := enabled(env(c.env), "OTEL_TRACES_EXPORTER", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"); got != c.want {
				t.Fatalf("enabled = %v, quero %v", got, c.want)
			}
		})
	}
}

func TestSetupSemEndpointNaoExporta(t *testing.T) {
	shutdown, status, err := Setup(context.Background(), Options{Service: "teste"}, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if status.Traces || status.Metrics {
		t.Fatalf("status = %+v, quero tudo desligado", status)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestSampleRatio(t *testing.T) {
	for in, want := range map[string]float64{"": 1, "0.25": 0.25, "abc": 1, "2": 1} {
		if got := sampleRatio(env(map[string]string{"OTEL_TRACES_SAMPLER_ARG": in})); got != want {
			t.Errorf("sampleRatio(%q) = %v, quero %v", in, got, want)
		}
	}
}

func TestLogHandlerIncluiTraceID(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(LogHandler(slog.NewJSONHandler(&buf, nil))).With("service", "teste")

	traceID, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	spanID, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID, SpanID: spanID, TraceFlags: trace.FlagsSampled,
	}))
	logger.InfoContext(ctx, "oi")

	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["trace_id"] != traceID.String() || got["span_id"] != spanID.String() {
		t.Fatalf("log sem trace: %v", got)
	}

	buf.Reset()
	logger.Info("sem span")
	if bytes.Contains(buf.Bytes(), []byte("trace_id")) {
		t.Fatalf("log sem span não deveria ter trace_id: %s", buf.String())
	}
}
