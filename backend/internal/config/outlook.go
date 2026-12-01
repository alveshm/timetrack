package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/alveshm/timetrack/backend/internal/secretbox"
)

// OutlookScopes são as permissões delegadas pedidas à Microsoft: ler a
// agenda, ler o perfil (nome e e-mail da conta) e offline_access, que traz o
// refresh token para o worker ler a agenda sem a pessoa estar online.
var OutlookScopes = []string{"offline_access", "User.Read", "Calendars.Read"}

// Outlook é a configuração das sugestões do Outlook (M14): a conexão da conta
// Microsoft de cada pessoa e a leitura da agenda pelo Microsoft Graph. A API
// e o worker leem.
type Outlook struct {
	// Enabled é false quando não há registro de app (OUTLOOK_CLIENT_ID e
	// ENTRA_CLIENT_ID vazios), com OUTLOOK_ENABLED=false ou quando só há o
	// login Microsoft sem TOKEN_ENCRYPTION_KEY: a tela mostra "não configurada".
	Enabled bool
	// ClientID e ClientSecret são do registro de app no Entra ID. Sem
	// OUTLOOK_CLIENT_ID, usa o mesmo registro do login Microsoft (ENTRA_*).
	ClientID     string
	ClientSecret string
	// TenantID limita as contas aceitas. Padrão: ENTRA_TENANT_ID, ou
	// "organizations" (qualquer conta corporativa) sem login Microsoft.
	TenantID string
	// Authority é o endereço do Microsoft identity platform. Padrão:
	// ENTRA_AUTHORITY ou https://login.microsoftonline.com.
	Authority string
	// GraphURL é a raiz da API do Graph. Padrão: https://graph.microsoft.com/v1.0.
	GraphURL string
	// CallbackURL é PUBLIC_URL + /api/v1/integrations/outlook/callback e
	// precisa estar cadastrada no registro de app (Web > Redirect URIs).
	CallbackURL string
	// WebhookURL recebe as notificações do Graph. Padrão: PUBLIC_URL +
	// /api/v1/webhooks/msgraph quando PUBLIC_URL é https; o Graph só chama
	// https, então em http fica vazio e as sugestões chegam só pela leitura
	// periódica. OUTLOOK_WEBHOOK_URL=off desliga.
	WebhookURL string
	// SyncInterval é de quanto em quanto tempo a agenda de cada pessoa é lida
	// mesmo sem notificação (cobre notificações perdidas).
	SyncInterval time.Duration
	// PastDays e FutureDays definem a janela lida: de PastDays atrás até
	// FutureDays à frente.
	PastDays   int
	FutureDays int
	// TokenKeys cifram os tokens no banco (as mesmas TOKEN_ENCRYPTION_KEY do Jira).
	TokenKeys [][]byte
}

// AuthorizeURL e TokenURL são os endpoints OAuth 2.0 do tenant.
func (o Outlook) AuthorizeURL() string {
	return o.Authority + "/" + o.TenantID + "/oauth2/v2.0/authorize"
}

// TokenURL é o endpoint que troca o código e renova os tokens.
func (o Outlook) TokenURL() string { return o.Authority + "/" + o.TenantID + "/oauth2/v2.0/token" }

// LoadOutlook lê a configuração do Outlook. publicURL é o PUBLIC_URL (no
// worker, lido direto do ambiente: ele monta o endereço do webhook).
func LoadOutlook(publicURL string) (Outlook, error) {
	return loadOutlook(publicURL, os.Getenv)
}

func loadOutlook(publicURL string, getenv func(string) string) (Outlook, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}
	publicURL = strings.TrimRight(publicURL, "/")
	if publicURL == "" {
		publicURL = "http://localhost:5173"
	}
	o := Outlook{
		ClientID:     get("OUTLOOK_CLIENT_ID", ""),
		ClientSecret: get("OUTLOOK_CLIENT_SECRET", ""),
		TenantID:     get("OUTLOOK_TENANT_ID", get("ENTRA_TENANT_ID", "organizations")),
		Authority:    strings.TrimRight(get("OUTLOOK_AUTHORITY", get("ENTRA_AUTHORITY", "https://login.microsoftonline.com")), "/"),
		GraphURL:     strings.TrimRight(get("GRAPH_API_URL", "https://graph.microsoft.com/v1.0"), "/"),
		CallbackURL:  publicURL + "/api/v1/integrations/outlook/callback",
	}
	reused := false
	if o.ClientID == "" && o.ClientSecret == "" {
		// Reaproveita o registro de app do login Microsoft.
		o.ClientID, o.ClientSecret = get("ENTRA_CLIENT_ID", ""), get("ENTRA_CLIENT_SECRET", "")
		reused = o.ClientID != ""
	}
	enabled, err := parseBool("OUTLOOK_ENABLED", get("OUTLOOK_ENABLED", "true"))
	if err != nil {
		return Outlook{}, err
	}
	keyStr := get("TOKEN_ENCRYPTION_KEY", "")
	if o.ClientID == "" || !enabled || (reused && keyStr == "") {
		// Com só o login Microsoft e sem chave para cifrar tokens, o Outlook
		// fica desligado em vez de impedir a API de subir.
		return Outlook{TenantID: o.TenantID, CallbackURL: o.CallbackURL}, nil
	}
	o.Enabled = true
	if o.ClientSecret == "" {
		return Outlook{}, fmt.Errorf("OUTLOOK_CLIENT_ID definido sem OUTLOOK_CLIENT_SECRET")
	}
	for _, kv := range [][2]string{{"OUTLOOK_AUTHORITY", o.Authority}, {"GRAPH_API_URL", o.GraphURL}} {
		if u, err := url.Parse(kv[1]); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return Outlook{}, fmt.Errorf("%s inválida %q", kv[0], kv[1])
		}
	}

	switch hook := get("OUTLOOK_WEBHOOK_URL", ""); {
	case strings.EqualFold(hook, "off"):
	case hook != "":
		if u, err := url.Parse(hook); err != nil || u.Scheme != "https" || u.Host == "" {
			return Outlook{}, fmt.Errorf("OUTLOOK_WEBHOOK_URL precisa ser https (o Graph só chama https), não %q", hook)
		}
		o.WebhookURL = hook
	case strings.HasPrefix(publicURL, "https://"):
		o.WebhookURL = publicURL + "/api/v1/webhooks/msgraph"
	}

	if o.SyncInterval, err = time.ParseDuration(get("OUTLOOK_SYNC_INTERVAL", "5m")); err != nil || o.SyncInterval < time.Minute {
		return Outlook{}, fmt.Errorf("OUTLOOK_SYNC_INTERVAL inválido (duração de pelo menos 1m, por exemplo 5m)")
	}
	if o.PastDays, err = strconv.Atoi(get("OUTLOOK_PAST_DAYS", "14")); err != nil || o.PastDays < 0 || o.PastDays > 90 {
		return Outlook{}, fmt.Errorf("OUTLOOK_PAST_DAYS inválido (0 a 90)")
	}
	if o.FutureDays, err = strconv.Atoi(get("OUTLOOK_FUTURE_DAYS", "28")); err != nil || o.FutureDays < 1 || o.FutureDays > 90 {
		return Outlook{}, fmt.Errorf("OUTLOOK_FUTURE_DAYS inválido (1 a 90)")
	}

	if keyStr == "" {
		return Outlook{}, fmt.Errorf("as sugestões do Outlook precisam de TOKEN_ENCRYPTION_KEY (gere com: openssl rand -base64 32)")
	}
	k, err := secretbox.ParseKey(keyStr)
	if err != nil {
		return Outlook{}, fmt.Errorf("TOKEN_ENCRYPTION_KEY: %w", err)
	}
	o.TokenKeys = append(o.TokenKeys, k)
	if old := get("TOKEN_ENCRYPTION_KEY_OLD", ""); old != "" {
		k, err := secretbox.ParseKey(old)
		if err != nil {
			return Outlook{}, fmt.Errorf("TOKEN_ENCRYPTION_KEY_OLD: %w", err)
		}
		o.TokenKeys = append(o.TokenKeys, k)
	}
	return o, nil
}
