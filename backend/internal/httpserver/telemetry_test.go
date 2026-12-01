package httpserver

import (
	"net/http"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
)

func TestSpanComNomeDaRota(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	ts := newTestServer(t, fakeDB{})
	get(t, ts.URL+"/healthz", nil)
	if code := get(t, ts.URL+"/api/v1/health", nil); code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}

	spans := rec.Ended()
	if len(spans) != 1 {
		t.Fatalf("quero 1 span (o /healthz fica de fora), veio %d", len(spans))
	}
	s := spans[0]
	if s.Name() != "GET /api/v1/health" {
		t.Fatalf("nome do span = %q", s.Name())
	}
	var route attribute.Value
	for _, a := range s.Attributes() {
		if a.Key == semconv.HTTPRouteKey {
			route = a.Value
		}
	}
	if route.AsString() != "/api/v1/health" {
		t.Fatalf("http.route = %q", route.AsString())
	}
}
