package api

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/buildinfo"
	"github.com/alveshm/timetrack/backend/internal/db"
)

// Pinger é o que o health check precisa do banco. *pgxpool.Pool satisfaz.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Users é o que os handlers de sessão leem das pessoas. *db.Queries satisfaz.
type Users interface {
	GetUserWithOrganization(ctx context.Context, id uuid.UUID) (db.GetUserWithOrganizationRow, error)
}

// Store é o banco com transações. *pgxpool.Pool satisfaz; as rotas de
// atividades e administração precisam dele.
type Store interface {
	db.DBTX
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Server implementa StrictServerInterface.
type Server struct {
	db    Pinger
	users Users
	// store é o mesmo db quando ele aceita queries e transações (o pool da
	// API). Atende atividades e administração; fica nil em testes que só
	// usam o health check.
	store Store
	// entries atende /time-entries (ver WithTimeEntries).
	entries *timeEntries
	// clock troca o relógio dos lançamentos e do timer (ver WithClock).
	clock func() time.Time
	// timerHub entrega as mudanças do timer em /timer/events (ver WithTimer).
	timerHub *TimerHub
	// exposeErrors inclui a mensagem de erro real das dependências no health
	// check. Fica ligado só em desenvolvimento para não vazar hosts e usuários.
	exposeErrors bool
	// jira é a integração com o Jira (M05). Nil responde not_configured.
	jira JiraIntegration
	// outlook é a agenda do Outlook (M14). Nil responde not_configured.
	outlook OutlookIntegration
}

var _ StrictServerInterface = (*Server)(nil)

// Option liga partes opcionais do Server. Cada módulo que precisa de
// dependências próprias traz a sua (WithTimeEntries, por exemplo).
type Option func(*Server)

// WithClock troca o relógio usado pelos lançamentos e pelo timer (padrão
// time.Now). Serve para testes que avançam o tempo.
func WithClock(now func() time.Time) Option {
	return func(s *Server) { s.clock = now }
}

// NewServer cria a implementação dos handlers.
func NewServer(db Pinger, users Users, exposeErrors bool, opts ...Option) *Server {
	s := &Server{db: db, users: users, exposeErrors: exposeErrors}
	if st, ok := db.(Store); ok {
		s.store = st
	}
	for _, o := range opts {
		o(s)
	}
	if s.clock != nil && s.entries != nil {
		s.entries.now = s.clock
	}
	return s
}

// GetMe devolve a pessoa da sessão. Lê só pelo UserID da sessão: não há
// parâmetro que permita pedir outra pessoa.
func (s *Server) GetMe(ctx context.Context, _ GetMeRequestObject) (GetMeResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return GetMe401JSONResponse{UnauthenticatedJSONResponse{Code: "unauthenticated", Message: "faça login para continuar"}}, nil
	}
	u, err := s.users.GetUserWithOrganization(ctx, p.UserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return GetMe401JSONResponse{UnauthenticatedJSONResponse{Code: "unauthenticated", Message: "faça login para continuar"}}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetMe200JSONResponse{
		Id:           u.ID,
		Email:        u.Email,
		Name:         u.Name,
		Role:         Role(u.Role),
		Timezone:     u.Timezone,
		Organization: OrganizationRef{Id: u.OrganizationID, Name: u.OrganizationName},
		CsrfToken:    p.CSRFToken,
	}, nil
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
