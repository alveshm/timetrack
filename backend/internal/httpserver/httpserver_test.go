package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alveshm/timetrack/backend/internal/api"
)

type fakeDB struct{ err error }

func (f fakeDB) Ping(context.Context) error { return f.err }

// noAuth deixa tudo passar: estes testes olham só o roteamento e os
// middlewares comuns. O login e a proteção das rotas são testados em internal/auth.
type noAuth struct{}

func (noAuth) Routes(*http.ServeMux)                     {}
func (noAuth) Middleware(next http.Handler) http.Handler { return next }

func newTestServer(t *testing.T, db api.Pinger) *httptest.Server {
	return newTestServerWith(t, db, true)
}

func newTestServerWith(t *testing.T, db api.Pinger, exposeErrors bool) *httptest.Server {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ts := httptest.NewServer(New(logger, api.NewServer(db, nil, exposeErrors), noAuth{}))
	t.Cleanup(ts.Close)
	return ts
}

func get(t *testing.T, url string, out any) int {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			t.Fatalf("corpo inválido: %v", err)
		}
	}
	return res.StatusCode
}

func TestHealthOK(t *testing.T) {
	ts := newTestServer(t, fakeDB{})
	var h api.Health
	if code := get(t, ts.URL+"/api/v1/health", &h); code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	if h.Status != api.Ok || h.Checks["database"].Status != api.Ok {
		t.Fatalf("health = %+v", h)
	}
}

func TestHealthDegradedWhenDatabaseDown(t *testing.T) {
	ts := newTestServer(t, fakeDB{err: errors.New("connection refused")})
	var h api.Health
	if code := get(t, ts.URL+"/api/v1/health", &h); code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", code)
	}
	db := h.Checks["database"]
	if h.Status != api.Degraded || db.Error == nil || *db.Error != "connection refused" {
		t.Fatalf("health = %+v", h)
	}
}

func TestHealthHidesErrorDetailsOutsideDevelopment(t *testing.T) {
	ts := newTestServerWith(t, fakeDB{err: errors.New("dial tcp 10.0.0.5:5432: refused")}, false)
	var h api.Health
	get(t, ts.URL+"/api/v1/health", &h)
	if msg := h.Checks["database"].Error; msg == nil || *msg != "indisponível" {
		t.Fatalf("erro deveria ser genérico, veio %v", msg)
	}
}

func TestVersion(t *testing.T) {
	ts := newTestServer(t, fakeDB{})
	var v api.Version
	if code := get(t, ts.URL+"/api/v1/version", &v); code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	if v.Version == "" || v.Commit == "" {
		t.Fatalf("version = %+v", v)
	}
}

func TestLivenessAndSpec(t *testing.T) {
	ts := newTestServer(t, fakeDB{err: errors.New("down")})
	if code := get(t, ts.URL+"/healthz", nil); code != http.StatusNoContent {
		t.Fatalf("/healthz = %d, deve responder mesmo com o banco fora", code)
	}
	var spec struct {
		OpenAPI string         `json:"openapi"`
		Paths   map[string]any `json:"paths"`
	}
	if code := get(t, ts.URL+"/api/v1/openapi.json", &spec); code != http.StatusOK {
		t.Fatalf("openapi.json = %d", code)
	}
	if spec.OpenAPI == "" || spec.Paths["/health"] == nil {
		t.Fatalf("especificação incompleta: %+v", spec)
	}
}

func TestUnknownRouteIs404(t *testing.T) {
	ts := newTestServer(t, fakeDB{})
	if code := get(t, ts.URL+"/api/v1/nada", nil); code != http.StatusNotFound {
		t.Fatalf("status = %d", code)
	}
}
