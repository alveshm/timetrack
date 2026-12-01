package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/alveshm/timetrack/backend/internal/secretbox"
)

// JiraScopes são as permissões pedidas à Atlassian. offline_access traz o
// refresh token; read:jira-user lê a conta; read/write:jira-work servem ao
// seletor de issues (M08), à criação de issue (M12) e aos worklogs (M13).
var JiraScopes = []string{"read:jira-work", "write:jira-work", "read:jira-user", "offline_access"}

// Jira é a configuração da integração com o Jira Cloud (OAuth 2.0 3LO).
// Só a API lê.
type Jira struct {
	// Enabled é false quando JIRA_CLIENT_ID está vazio: a tela mostra a
	// integração como "não configurada" e o resto do sistema funciona.
	Enabled bool
	// ClientID e ClientSecret vêm do app OAuth 2.0 criado no Atlassian
	// Developer Console (https://developer.atlassian.com/console/myapps/).
	ClientID     string
	ClientSecret string
	// AuthURL é o servidor de autorização. Padrão: https://auth.atlassian.com.
	AuthURL string
	// APIURL é o gateway da API. Padrão: https://api.atlassian.com.
	APIURL string
	// SiteURL fixa o site Jira (por exemplo https://empresa.atlassian.net)
	// quando a conta Atlassian das pessoas enxerga mais de um site. Vazio: usa
	// o único site disponível, ou o que a organização já conectou.
	SiteURL string
	// CallbackURL é PUBLIC_URL + /api/v1/integrations/jira/callback e precisa
	// estar cadastrada no app da Atlassian.
	CallbackURL string
	// TokenKeys cifram os tokens no banco. A primeira cifra; as outras só
	// decifram (rotação). Vêm de TOKEN_ENCRYPTION_KEY e TOKEN_ENCRYPTION_KEY_OLD.
	TokenKeys [][]byte
	// RateLimit é quantas chamadas por segundo cada pessoa faz ao Jira, e
	// RateBurst quantas podem sair de uma vez.
	RateLimit float64
	RateBurst int
}

// LoadJira lê a configuração do Jira. publicURL é o PUBLIC_URL já validado em
// LoadAuth.
func LoadJira(publicURL string) (Jira, error) {
	return loadJira(publicURL, os.Getenv)
}

func loadJira(publicURL string, getenv func(string) string) (Jira, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}
	j := Jira{
		ClientID:     get("JIRA_CLIENT_ID", ""),
		ClientSecret: get("JIRA_CLIENT_SECRET", ""),
		AuthURL:      strings.TrimRight(get("JIRA_AUTH_URL", "https://auth.atlassian.com"), "/"),
		APIURL:       strings.TrimRight(get("JIRA_API_URL", "https://api.atlassian.com"), "/"),
		SiteURL:      strings.TrimRight(get("JIRA_SITE_URL", ""), "/"),
		CallbackURL:  strings.TrimRight(publicURL, "/") + "/api/v1/integrations/jira/callback",
	}
	if j.ClientID == "" {
		return j, nil
	}
	j.Enabled = true

	if j.ClientSecret == "" {
		return Jira{}, fmt.Errorf("JIRA_CLIENT_ID definido sem JIRA_CLIENT_SECRET")
	}
	for _, kv := range [][2]string{{"JIRA_AUTH_URL", j.AuthURL}, {"JIRA_API_URL", j.APIURL}, {"JIRA_SITE_URL", j.SiteURL}} {
		if kv[1] == "" {
			continue
		}
		if u, err := url.Parse(kv[1]); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return Jira{}, fmt.Errorf("%s inválida %q", kv[0], kv[1])
		}
	}

	keyStr := get("TOKEN_ENCRYPTION_KEY", "")
	if keyStr == "" {
		return Jira{}, fmt.Errorf("a integração com o Jira precisa de TOKEN_ENCRYPTION_KEY (gere com: openssl rand -base64 32)")
	}
	k, err := secretbox.ParseKey(keyStr)
	if err != nil {
		return Jira{}, fmt.Errorf("TOKEN_ENCRYPTION_KEY: %w", err)
	}
	j.TokenKeys = append(j.TokenKeys, k)
	if old := get("TOKEN_ENCRYPTION_KEY_OLD", ""); old != "" {
		k, err := secretbox.ParseKey(old)
		if err != nil {
			return Jira{}, fmt.Errorf("TOKEN_ENCRYPTION_KEY_OLD: %w", err)
		}
		j.TokenKeys = append(j.TokenKeys, k)
	}

	if j.RateLimit, err = strconv.ParseFloat(get("JIRA_RATE_LIMIT", "5"), 64); err != nil || j.RateLimit <= 0 {
		return Jira{}, fmt.Errorf("JIRA_RATE_LIMIT inválido (chamadas por segundo, maior que zero)")
	}
	if j.RateBurst, err = strconv.Atoi(get("JIRA_RATE_BURST", "10")); err != nil || j.RateBurst < 1 {
		return Jira{}, fmt.Errorf("JIRA_RATE_BURST inválido (inteiro maior que zero)")
	}
	return j, nil
}
