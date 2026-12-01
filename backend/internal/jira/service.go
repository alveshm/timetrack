// Package jira liga cada pessoa ao Jira Cloud (M05).
//
// A conexão é OAuth 2.0 3LO por pessoa: a pessoa autoriza o app com a própria
// conta Atlassian, e tudo o que o sistema faz no Jira sai em nome dela (as
// permissões do Jira valem como valem para ela). Os tokens ficam cifrados no
// banco (pacote secretbox) e são renovados aqui antes de vencer.
//
// Para chamar o Jira em nome de alguém, peça um Client com Service.Client. Os
// módulos seguintes acrescentam métodos ao Client: busca de issues (M08),
// criação de issue (M12) e worklogs (M13).
package jira

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"golang.org/x/oauth2"
	"golang.org/x/time/rate"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/config"
	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/secretbox"
)

// Provider é o valor de integration_connections.provider.
const Provider = "jira"

// ConnectPath é a rota que o navegador abre para conectar o Jira.
const ConnectPath = "/api/v1/integrations/jira/connect"

// Estados da conexão de uma pessoa, iguais ao enum JiraConnectionStatus do contrato.
const (
	StateNotConfigured = "not_configured"
	StateNotConnected  = "not_connected"
	StateConnected     = "connected"
	StateNeedsReauth   = "needs_reauth"
)

var (
	// ErrNotConfigured: o sistema não tem app da Atlassian (JIRA_CLIENT_ID vazio).
	ErrNotConfigured = errors.New("jira: integração não configurada")
	// ErrNotConnected: a pessoa não conectou o Jira.
	ErrNotConnected = errors.New("jira: a pessoa não conectou o Jira")
	// ErrNeedsReauth: a Atlassian recusou os tokens; a pessoa precisa conectar de novo.
	ErrNeedsReauth = errors.New("jira: é preciso conectar o Jira de novo")
)

// Status é o estado da conexão de uma pessoa.
type Status struct {
	State       string
	SiteID      string
	SiteURL     string
	SiteName    string
	AccountID   string
	DisplayName string
	ConnectedAt time.Time
	LastError   string
}

// Service guarda as conexões e cria clientes do Jira.
type Service struct {
	cfg    config.Jira
	pool   *pgxpool.Pool
	q      *db.Queries
	box    *secretbox.Box
	oauth  *oauth2.Config
	http   *http.Client
	logger *slog.Logger

	limiters sync.Map // uuid.UUID -> *rate.Limiter

	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
}

// NewService cria o serviço. Com a integração desligada (cfg.Enabled false) o
// serviço responde not_configured e não chama a Atlassian.
func NewService(cfg config.Jira, pool *pgxpool.Pool, logger *slog.Logger) (*Service, error) {
	s := &Service{
		cfg:    cfg,
		pool:   pool,
		q:      db.New(pool),
		logger: logger,
		http: &http.Client{
			Timeout:   30 * time.Second,
			Transport: otelhttp.NewTransport(http.DefaultTransport),
		},
		now:   time.Now,
		sleep: sleepCtx,
	}
	if !cfg.Enabled {
		return s, nil
	}
	box, err := secretbox.New(cfg.TokenKeys...)
	if err != nil {
		return nil, err
	}
	s.box = box
	s.oauth = &oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		RedirectURL:  cfg.CallbackURL,
		Scopes:       config.JiraScopes,
		Endpoint: oauth2.Endpoint{
			AuthURL:   cfg.AuthURL + "/authorize",
			TokenURL:  cfg.AuthURL + "/oauth/token",
			AuthStyle: oauth2.AuthStyleInParams,
		},
	}
	return s, nil
}

// Enabled diz se a integração está configurada.
func (s *Service) Enabled() bool { return s.cfg.Enabled }

// Status devolve o estado gravado da conexão da pessoa, sem chamar o Jira.
func (s *Service) Status(ctx context.Context, userID uuid.UUID) (Status, error) {
	if !s.cfg.Enabled {
		return Status{State: StateNotConfigured}, nil
	}
	c, err := s.q.GetIntegrationConnection(ctx, db.GetIntegrationConnectionParams{UserID: userID, Provider: Provider})
	if errors.Is(err, pgx.ErrNoRows) {
		return Status{State: StateNotConnected}, nil
	}
	if err != nil {
		return Status{}, err
	}
	return statusOf(c), nil
}

func statusOf(c db.IntegrationConnection) Status {
	st := Status{
		State:       StateConnected,
		SiteID:      c.SiteID,
		SiteURL:     c.SiteUrl,
		SiteName:    c.SiteName,
		AccountID:   c.ExternalAccountID,
		DisplayName: c.DisplayName,
		ConnectedAt: c.CreatedAt,
		LastError:   c.LastError,
	}
	if c.Status == "needs_reauth" {
		st.State = StateNeedsReauth
	}
	return st
}

// Disconnect apaga os tokens da pessoa. Não é erro se ela não estava conectada.
// A conta do Jira (users.jira_account_id) fica: os worklogs já enviados (M13)
// continuam ligados à pessoa.
func (s *Service) Disconnect(ctx context.Context, p auth.Principal) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // depois do Commit não faz nada
	q := s.q.WithTx(tx)
	id, err := q.DeleteIntegrationConnection(ctx, db.DeleteIntegrationConnectionParams{UserID: p.UserID, Provider: Provider})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := audit(ctx, q, p, id, "disconnect", nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	s.limiters.Delete(p.UserID)
	s.logger.InfoContext(ctx, "jira desconectado", "user_id", p.UserID)
	return nil
}

// Verify testa a conexão: renova o token se preciso e lê a conta no Jira.
// Devolve o estado depois do teste; ErrNeedsReauth vira Status needs_reauth.
func (s *Service) Verify(ctx context.Context, p auth.Principal) (Status, error) {
	if !s.cfg.Enabled {
		return Status{State: StateNotConfigured}, ErrNotConfigured
	}
	c, err := s.Client(ctx, p.UserID)
	if err == nil {
		_, err = c.Myself(ctx)
	}
	if err != nil && !errors.Is(err, ErrNeedsReauth) {
		return Status{}, err
	}
	return s.Status(ctx, p.UserID)
}

func (s *Service) limiter(userID uuid.UUID) *rate.Limiter {
	if l, ok := s.limiters.Load(userID); ok {
		return l.(*rate.Limiter)
	}
	l, _ := s.limiters.LoadOrStore(userID, rate.NewLimiter(rate.Limit(s.cfg.RateLimit), s.cfg.RateBurst))
	return l.(*rate.Limiter)
}

func audit(ctx context.Context, q *db.Queries, p auth.Principal, connID uuid.UUID, action string, diff []byte) error {
	if diff == nil {
		diff = []byte("{}")
	}
	actor := p.UserID
	if err := q.InsertAuditLog(ctx, db.InsertAuditLogParams{
		OrganizationID: p.OrganizationID,
		ActorID:        &actor,
		Entity:         "integration_connection",
		EntityID:       connID,
		Action:         action,
		Diff:           diff,
	}); err != nil {
		return fmt.Errorf("gravar auditoria: %w", err)
	}
	return nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
