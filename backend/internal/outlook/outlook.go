// Package outlook liga a agenda do Outlook de cada pessoa ao calendário de
// lançamentos (M14): as reuniões viram sugestões de lançamento.
//
// O login padrão é com e-mail e senha, então a conta Microsoft é conectada à
// parte, como o Jira (M05): a pessoa autoriza o app com a própria conta
// (OAuth 2.0, escopo Calendars.Read) e os tokens ficam cifrados em
// integration_connections. O worker lê a agenda pelo delta do Microsoft Graph
// (/me/calendarView/delta) e grava cada reunião em calendar_suggestions. Para
// a reunião nova aparecer em minutos, cada pessoa tem uma assinatura de
// webhook do Graph em /me/events: a notificação pede uma leitura, e a leitura
// periódica cobre notificações perdidas.
package outlook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"golang.org/x/oauth2"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/config"
	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/secretbox"
)

// Provider é o valor de integration_connections.provider.
const Provider = "outlook"

// Rotas fora do contrato OpenAPI (navegação do navegador e o webhook do Graph).
const (
	ConnectPath  = "/api/v1/integrations/outlook/connect"
	callbackPath = "/api/v1/integrations/outlook/callback"
	// WebhookPath recebe as notificações do Graph. É pública (sem sessão): a
	// autenticidade vem do clientState de cada assinatura.
	WebhookPath = "/api/v1/webhooks/msgraph"
)

// Estados da conexão, iguais ao enum OutlookConnectionStatus do contrato.
const (
	StateNotConfigured = "not_configured"
	StateNotConnected  = "not_connected"
	StateConnected     = "connected"
	StateNeedsReauth   = "needs_reauth"
)

var (
	// ErrNotConfigured: o sistema não tem registro de app da Microsoft.
	ErrNotConfigured = errors.New("outlook: integração não configurada")
	// ErrNotConnected: a pessoa não conectou a conta Microsoft.
	ErrNotConnected = errors.New("outlook: a pessoa não conectou a conta Microsoft")
	// ErrNeedsReauth: a Microsoft recusou os tokens; é preciso conectar de novo.
	ErrNeedsReauth = errors.New("outlook: é preciso conectar a conta Microsoft de novo")
)

// Status é o estado da conexão de uma pessoa.
type Status struct {
	State       string
	DisplayName string
	Email       string
	ConnectedAt time.Time
	// LastError é o motivo de needs_reauth ou o erro da última leitura.
	LastError    string
	LastSyncedAt *time.Time
	// Notifications diz se a assinatura de webhook está valendo (sem ela as
	// reuniões chegam só pela leitura periódica).
	Notifications bool
}

// Service guarda as conexões, lê as agendas e recebe os webhooks.
type Service struct {
	cfg    config.Outlook
	pool   *pgxpool.Pool
	q      *db.Queries
	box    *secretbox.Box
	oauth  *oauth2.Config
	http   *http.Client
	logger *slog.Logger
	now    func() time.Time
}

// NewService cria o serviço. Desligado (cfg.Enabled false), responde
// not_configured e não chama a Microsoft.
func NewService(cfg config.Outlook, pool *pgxpool.Pool, logger *slog.Logger) (*Service, error) {
	s := &Service{
		cfg:    cfg,
		pool:   pool,
		q:      db.New(pool),
		logger: logger,
		http: &http.Client{
			Timeout:   30 * time.Second,
			Transport: otelhttp.NewTransport(http.DefaultTransport),
		},
		now: time.Now,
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
		Scopes:       config.OutlookScopes,
		Endpoint: oauth2.Endpoint{
			AuthURL:   cfg.AuthorizeURL(),
			TokenURL:  cfg.TokenURL(),
			AuthStyle: oauth2.AuthStyleInParams,
		},
	}
	return s, nil
}

// Enabled diz se a integração está configurada.
func (s *Service) Enabled() bool { return s.cfg.Enabled }

// SyncInterval é o intervalo da leitura periódica de cada agenda.
func (s *Service) SyncInterval() time.Duration { return s.cfg.SyncInterval }

// Status devolve o estado gravado da conexão, sem chamar a Microsoft.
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
	st := Status{
		State:       StateConnected,
		DisplayName: c.DisplayName,
		Email:       c.SiteName,
		ConnectedAt: c.CreatedAt,
		LastError:   c.LastError,
	}
	if c.Status == "needs_reauth" {
		st.State = StateNeedsReauth
		return st, nil
	}
	cal, err := s.q.GetOutlookCalendar(ctx, userID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Status{}, err
	}
	if err == nil {
		st.LastSyncedAt = cal.LastSyncedAt
		if cal.LastError != "" {
			st.LastError = cal.LastError
		}
		st.Notifications = cal.SubscriptionID != nil && cal.SubscriptionExpiresAt != nil && cal.SubscriptionExpiresAt.After(s.now())
	}
	return st, nil
}

// RequestSync pede uma leitura da agenda (o botão "Sincronizar agora"). O
// worker pega o pedido na próxima varredura, em segundos.
func (s *Service) RequestSync(ctx context.Context, userID uuid.UUID) error {
	if !s.cfg.Enabled {
		return ErrNotConfigured
	}
	c, err := s.q.GetIntegrationConnection(ctx, db.GetIntegrationConnectionParams{UserID: userID, Provider: Provider})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotConnected
	}
	if err != nil {
		return err
	}
	if c.Status == "needs_reauth" {
		return ErrNeedsReauth
	}
	n, err := s.q.RequestOutlookSync(ctx, userID)
	if err != nil {
		return err
	}
	if n == 0 {
		return s.q.UpsertOutlookCalendar(ctx, db.UpsertOutlookCalendarParams{UserID: userID, ConnectionID: c.ID})
	}
	return nil
}

// Disconnect cancela a assinatura de webhook (se der), apaga os tokens, o
// estado da leitura e as sugestões. Não é erro se a pessoa não estava conectada.
func (s *Service) Disconnect(ctx context.Context, p auth.Principal) error {
	if s.cfg.Enabled {
		s.deleteSubscription(ctx, p.UserID)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // depois do Commit não faz nada
	q := s.q.WithTx(tx)
	if err := q.DeleteOutlookSuggestions(ctx, p.UserID); err != nil {
		return err
	}
	id, err := q.DeleteIntegrationConnection(ctx, db.DeleteIntegrationConnectionParams{UserID: p.UserID, Provider: Provider})
	if errors.Is(err, pgx.ErrNoRows) {
		return tx.Commit(ctx)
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
	s.logger.InfoContext(ctx, "outlook desconectado", "user_id", p.UserID)
	return nil
}

// deleteSubscription cancela a assinatura no Graph. Falhar aqui não impede
// desconectar: a assinatura vence sozinha em até 3 dias, e as notificações de
// uma assinatura desconhecida são ignoradas.
func (s *Service) deleteSubscription(ctx context.Context, userID uuid.UUID) {
	cal, err := s.q.GetOutlookCalendar(ctx, userID)
	if err != nil || cal.SubscriptionID == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cl, err := s.client(ctx, userID)
	if err == nil {
		err = cl.do(ctx, http.MethodDelete, "/subscriptions/"+*cal.SubscriptionID, nil, nil)
	}
	if err != nil && !isStatus(err, http.StatusNotFound) {
		s.logger.WarnContext(ctx, "não deu para cancelar a assinatura do graph", "user_id", userID, "err", err)
	}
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

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
