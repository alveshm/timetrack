package api

import (
	"context"
	"time"

	"github.com/alveshm/timetrack/backend/internal/buildinfo"
)

// Pinger é o que o health check precisa do banco. *pgxpool.Pool satisfaz.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Server implementa StrictServerInterface.
type Server struct {
	db Pinger
	// exposeErrors inclui a mensagem de erro real das dependências no health
	// check. Fica ligado só em desenvolvimento para não vazar hosts e usuários.
	exposeErrors bool
}

var _ StrictServerInterface = (*Server)(nil)

// NewServer cria a implementação dos handlers.
func NewServer(db Pinger, exposeErrors bool) *Server {
	return &Server{db: db, exposeErrors: exposeErrors}
}

// GetHealth verifica o banco e responde 200 ou 503.
func (s *Server) GetHealth(ctx context.Context, _ GetHealthRequestObject) (GetHealthResponseObject, error) {
	checks := map[string]Check{"database": s.checkDatabase(ctx)}

	status := Ok
	for _, c := range checks {
		if c.Status != Ok {
			status = Degraded
		}
	}
	body := Health{Status: status, Checks: checks}
	if status != Ok {
		return GetHealth503JSONResponse(body), nil
	}
	return GetHealth200JSONResponse(body), nil
}

func (s *Server) checkDatabase(ctx context.Context) Check {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	start := time.Now()
	err := s.db.Ping(ctx)
	latency := time.Since(start).Milliseconds()

	c := Check{Status: Ok, LatencyMs: &latency}
	if err != nil {
		msg := "indisponível"
		if s.exposeErrors {
			msg = err.Error()
		}
		c.Status = Degraded
		c.Error = &msg
	}
	return c
}

// GetVersion devolve a versão gravada no binário.
func (s *Server) GetVersion(_ context.Context, _ GetVersionRequestObject) (GetVersionResponseObject, error) {
	return GetVersion200JSONResponse{Version: buildinfo.Version, Commit: buildinfo.Commit}, nil
}
