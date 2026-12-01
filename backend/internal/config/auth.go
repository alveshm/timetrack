package config

import (
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// Modos de login.
const (
	// AuthModeEntra faz login com a conta Microsoft (OIDC no Entra ID).
	AuthModeEntra = "entra"
	// AuthModeDev mostra um formulário em que se escolhe e-mail, nome e papel,
	// sem Microsoft. Só é aceito com APP_ENV=development.
	AuthModeDev = "dev"
)

// Auth é a configuração de login e sessões. Só a API lê (o worker e o
// migrate não precisam dela).
type Auth struct {
	// Mode é AuthModeEntra ou AuthModeDev.
	Mode string
	// PublicURL é o endereço pelo qual as pessoas abrem o sistema (o do
	// frontend, que encaminha /api). O callback do OIDC fica em
	// PublicURL + /api/v1/auth/callback e precisa estar cadastrado no Entra ID.
	PublicURL string
	// EntraTenantID é o "Directory (tenant) ID" do registro de app. Só contas
	// desse tenant entram.
	EntraTenantID string
	// EntraClientID é o "Application (client) ID" do registro de app.
	EntraClientID string
	// EntraClientSecret é um segredo do registro de app (Certificates & secrets).
	EntraClientSecret string
	// EntraAuthority troca o endereço do Entra ID (para nuvens soberanas ou
	// para um provedor OIDC de teste). Padrão: https://login.microsoftonline.com.
	EntraAuthority string
	// SessionIdleTimeout encerra a sessão depois desse tempo sem uso.
	SessionIdleTimeout time.Duration
	// SessionMaxAge é a duração máxima de uma sessão, mesmo em uso.
	SessionMaxAge time.Duration
	// CookieSecure marca o cookie como Secure. Desligado só quando PublicURL é http.
	CookieSecure bool
	// DefaultOrganizationName é o nome dado à organização criada no primeiro login.
	DefaultOrganizationName string
}

// Issuer devolve o emissor esperado nos ID tokens do tenant.
func (a Auth) Issuer() string {
	return strings.TrimRight(a.EntraAuthority, "/") + "/" + a.EntraTenantID + "/v2.0"
}

// CallbackURL devolve a URL de retorno do OIDC.
func (a Auth) CallbackURL() string {
	return strings.TrimRight(a.PublicURL, "/") + "/api/v1/auth/callback"
}

// LoadAuth lê a configuração de login. appEnv é o APP_ENV já lido em Load.
//
// Sem ENTRA_CLIENT_ID, o modo é dev em desenvolvimento e erro nos outros
// ambientes. AUTH_MODE força um modo; AUTH_MODE=dev fora de desenvolvimento é erro.
func LoadAuth(appEnv string) (Auth, error) {
	return loadAuth(appEnv, os.Getenv)
}

func loadAuth(appEnv string, getenv func(string) string) (Auth, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}

	a := Auth{
		PublicURL:               strings.TrimRight(get("PUBLIC_URL", "http://localhost:5173"), "/"),
		EntraTenantID:           get("ENTRA_TENANT_ID", ""),
		EntraClientID:           get("ENTRA_CLIENT_ID", ""),
		EntraClientSecret:       get("ENTRA_CLIENT_SECRET", ""),
		EntraAuthority:          get("ENTRA_AUTHORITY", "https://login.microsoftonline.com"),
		DefaultOrganizationName: get("DEFAULT_ORGANIZATION_NAME", "Minha organização"),
	}

	mode := get("AUTH_MODE", "")
	switch {
	case mode == "" && a.EntraClientID != "":
		mode = AuthModeEntra
	case mode == "" && appEnv == "development":
		mode = AuthModeDev
	case mode == "":
		return Auth{}, fmt.Errorf("login não configurado: defina ENTRA_TENANT_ID, ENTRA_CLIENT_ID e ENTRA_CLIENT_SECRET (APP_ENV=%s)", appEnv)
	}
	a.Mode = mode

	switch a.Mode {
	case AuthModeDev:
		if appEnv != "development" {
			return Auth{}, fmt.Errorf("AUTH_MODE=dev só é aceito com APP_ENV=development (APP_ENV=%s)", appEnv)
		}
	case AuthModeEntra:
		var missing []string
		for k, v := range map[string]string{
			"ENTRA_TENANT_ID":     a.EntraTenantID,
			"ENTRA_CLIENT_ID":     a.EntraClientID,
			"ENTRA_CLIENT_SECRET": a.EntraClientSecret,
		} {
			if v == "" {
				missing = append(missing, k)
			}
		}
		if len(missing) > 0 {
			return Auth{}, fmt.Errorf("AUTH_MODE=entra sem %s", strings.Join(sortStrings(missing), ", "))
		}
		// "common" e "organizations" aceitariam contas de qualquer empresa.
		switch strings.ToLower(a.EntraTenantID) {
		case "common", "organizations", "consumers":
			return Auth{}, fmt.Errorf("ENTRA_TENANT_ID precisa ser o id do tenant, não %q", a.EntraTenantID)
		}
	default:
		return Auth{}, fmt.Errorf("AUTH_MODE inválido %q (use entra ou dev)", a.Mode)
	}

	u, err := url.Parse(a.PublicURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Auth{}, fmt.Errorf("PUBLIC_URL inválida %q", a.PublicURL)
	}
	if u.Scheme == "http" && appEnv != "development" {
		return Auth{}, fmt.Errorf("PUBLIC_URL precisa ser https fora de desenvolvimento")
	}
	a.CookieSecure = u.Scheme == "https"

	if a.SessionIdleTimeout, err = parseDuration("SESSION_IDLE_TIMEOUT", get("SESSION_IDLE_TIMEOUT", "12h")); err != nil {
		return Auth{}, err
	}
	if a.SessionMaxAge, err = parseDuration("SESSION_MAX_AGE", get("SESSION_MAX_AGE", "168h")); err != nil {
		return Auth{}, err
	}
	if a.SessionIdleTimeout <= 0 || a.SessionMaxAge < a.SessionIdleTimeout {
		return Auth{}, fmt.Errorf("SESSION_MAX_AGE (%v) precisa ser maior ou igual a SESSION_IDLE_TIMEOUT (%v), e os dois positivos", a.SessionMaxAge, a.SessionIdleTimeout)
	}
	return a, nil
}

func sortStrings(s []string) []string {
	slices.Sort(s)
	return s
}
