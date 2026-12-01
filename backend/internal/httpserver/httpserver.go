// Package httpserver monta o roteador HTTP da API com os middlewares comuns.
package httpserver

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/alveshm/timetrack/backend/internal/api"
)

// BasePath é o prefixo de todas as rotas do contrato OpenAPI.
const BasePath = "/api/v1"

// Authenticator cuida do login e protege as rotas. *auth.Auth satisfaz.
type Authenticator interface {
	// Routes registra as rotas de login (/api/v1/auth/...).
	Routes(mux *http.ServeMux)
	// Middleware põe a pessoa da sessão no contexto e barra o que não pode passar.
	Middleware(next http.Handler) http.Handler
}

// Router registra rotas de navegação fora do contrato (por exemplo a conexão
// com o Jira, M05). Elas passam pelo mesmo middleware de autenticação.
type Router interface {
	Routes(mux *http.ServeMux)
}

// New devolve o handler raiz: rotas do contrato em /api/v1, a especificação em
// /api/v1/openapi.json, as rotas de login em /api/v1/auth e /healthz para a
// sonda de liveness do contêiner. Tudo em /api/v1 que não é público passa pelo
// authn (ver auth.Auth.Middleware).
//
// Cada requisição vira um span OpenTelemetry com o nome da rota (por exemplo
// "GET /api/v1/health") e entra na métrica http.server.request.duration. Sem
// exportador configurado isso não custa nada (ver o pacote telemetry).
func New(logger *slog.Logger, srv api.StrictServerInterface, authn Authenticator, routers ...Router) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET "+BasePath+"/openapi.json", serveSpec(logger))
	authn.Routes(mux)
	for _, r := range routers {
		r.Routes(mux)
	}

	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			logger.ErrorContext(r.Context(), "erro no handler", "err", err, "path", r.URL.Path)
			writeError(w, http.StatusInternalServerError, "internal", "erro interno")
		},
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:    BasePath,
		BaseRouter: mux,
		ErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		},
	})

	handler := recoverer(logger, requestLogger(logger, routeTagger(authn.Middleware(mux))))
	return otelhttp.NewHandler(handler, "http.server",
		otelhttp.WithFilter(func(r *http.Request) bool { return r.URL.Path != "/healthz" }),
		// O otelhttp renomeia o span no fim da requisição quando o ServeMux
		// preencheu r.Pattern.
		otelhttp.WithSpanNameFormatter(func(op string, r *http.Request) string {
			if route := routeOf(r); route != "" {
				return r.Method + " " + route
			}
			return op
		}),
	)
}

// routeTagger leva a rota que o ServeMux escolheu ao span e às métricas. O
// ServeMux grava r.Pattern na própria requisição, então a rota só existe
// depois que ele roda.
func routeTagger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		route := routeOf(r)
		if route == "" {
			return
		}
		attr := semconv.HTTPRoute(route)
		trace.SpanFromContext(r.Context()).SetAttributes(attr)
		if l, ok := otelhttp.LabelerFromContext(r.Context()); ok {
			l.Add(attr)
		}
	})
}

// routeOf devolve o caminho do padrão que atendeu a requisição, sem o método
// ("GET /api/v1/health" vira "/api/v1/health").
func routeOf(r *http.Request) string {
	p := r.Pattern
	if i := strings.IndexByte(p, ' '); i >= 0 {
		p = p[i+1:]
	}
	return p
}

func serveSpec(logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		spec, err := api.GetSwagger()
		if err != nil {
			logger.ErrorContext(r.Context(), "falha ao carregar a especificação", "err", err)
			writeError(w, http.StatusInternalServerError, "internal", "erro interno")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(spec)
	}
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(api.Error{Code: code, Message: msg})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap deixa o http.ResponseController achar o Flush do ResponseWriter
// original (o fluxo de eventos do timer depende disso).
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func requestLogger(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if r.URL.Path == "/healthz" {
			return
		}
		logger.InfoContext(r.Context(), "http",
			"method", r.Method,
			"path", r.URL.Path,
			"route", routeOf(r),
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

func recoverer(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				logger.ErrorContext(r.Context(), "panic", "value", v, "stack", string(debug.Stack()))
				writeError(w, http.StatusInternalServerError, "internal", "erro interno")
			}
		}()
		next.ServeHTTP(w, r)
	})
}
