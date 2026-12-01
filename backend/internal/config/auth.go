package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Auth é a configuração de login e sessões. Só a API lê (o worker e o
// migrate não precisam dela).
//
// Há dois jeitos de entrar, que podem estar ligados ao mesmo tempo:
// e-mail e senha (com cadastro pela própria tela) e a conta Microsoft
// (OIDC no Entra ID), que liga quando as três variáveis ENTRA_* existem.
type Auth struct {
	// PublicURL é o endereço pelo qual as pessoas abrem o sistema (o do
	// frontend, que encaminha /api). O callback do OIDC fica em
	// PublicURL + /api/v1/auth/callback e precisa estar cadastrado no Entra ID.
	PublicURL string

	// PasswordLogin liga o login com e-mail e senha.
	PasswordLogin bool
	// SignupEnabled deixa qualquer pessoa criar a própria conta com senha.
	SignupEnabled bool
	// SignupAllowedDomains limita o cadastro a e-mails desses domínios
	// (por exemplo "empresa.com.br"). Vazio aceita qualquer domínio.
	SignupAllowedDomains []string

	// EntraTenantID é o "Directory (tenant) ID" do registro de app. Só contas
	// desse tenant entram. Vazio desliga o login Microsoft.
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
	// DefaultOrganizationName é o nome dado à organização criada no primeiro acesso.
	DefaultOrganizationName string
}

// MicrosoftLogin diz se o login com a conta Microsoft está configurado.
func (a Auth) MicrosoftLogin() bool { return a.EntraClientID != "" }

// Issuer devolve o emissor esperado nos ID tokens do tenant.
func (a Auth) Issuer() string {
	return strings.TrimRight(a.EntraAuthority, "/") + "/" + a.EntraTenantID + "/v2.0"
}

// CallbackURL devolve a URL de retorno do OIDC.
func (a Auth) CallbackURL() string {
	return strings.TrimRight(a.PublicURL, "/") + "/api/v1/auth/callback"
}

// LoadAuth lê a configuração de login. appEnv é o APP_ENV já lido em Load.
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

	var err error
	if a.PasswordLogin, err = parseBool("PASSWORD_LOGIN", get("PASSWORD_LOGIN", "true")); err != nil {
		return Auth{}, err
	}
	if a.SignupEnabled, err = parseBool("SIGNUP_ENABLED", get("SIGNUP_ENABLED", "true")); err != nil {
		return Auth{}, err
	}
	a.SignupEnabled = a.SignupEnabled && a.PasswordLogin
	for _, d := range strings.Split(get("SIGNUP_ALLOWED_DOMAINS", ""), ",") {
		d = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(d), "@"))
		if d != "" {
			a.SignupAllowedDomains = append(a.SignupAllowedDomains, d)
		}
	}

	// As três ENTRA_* vêm juntas ou nenhuma.
	entra := map[string]string{
		"ENTRA_TENANT_ID":     a.EntraTenantID,
		"ENTRA_CLIENT_ID":     a.EntraClientID,
		"ENTRA_CLIENT_SECRET": a.EntraClientSecret,
	}
	var set, missing []string
	for k, v := range entra {
		if v == "" {
			missing = append(missing, k)
		} else {
			set = append(set, k)
		}
	}
	if len(set) > 0 && len(missing) > 0 {
		slices.Sort(missing)
		return Auth{}, fmt.Errorf("login Microsoft incompleto: falta %s", strings.Join(missing, ", "))
	}
	if a.MicrosoftLogin() {
		// "common" e "organizations" aceitariam contas de qualquer empresa.
		switch strings.ToLower(a.EntraTenantID) {
		case "common", "organizations", "consumers":
			return Auth{}, fmt.Errorf("ENTRA_TENANT_ID precisa ser o id do tenant, não %q", a.EntraTenantID)
		}
	}
	if !a.PasswordLogin && !a.MicrosoftLogin() {
		return Auth{}, fmt.Errorf("nenhum login ligado: deixe PASSWORD_LOGIN=true ou configure ENTRA_TENANT_ID, ENTRA_CLIENT_ID e ENTRA_CLIENT_SECRET")
	}

	u, err := url.Parse(a.PublicURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Auth{}, fmt.Errorf("PUBLIC_URL inválida %q", a.PublicURL)
	}
	if u.Scheme == "http" && appEnv != "development" && !isLocalhost(u.Hostname()) {
		return Auth{}, fmt.Errorf("PUBLIC_URL precisa ser https fora de desenvolvimento (ou apontar para localhost)")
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

func isLocalhost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func parseBool(key, s string) (bool, error) {
	b, err := strconv.ParseBool(s)
	if err != nil {
		return false, fmt.Errorf("%s inválido %q (use true ou false)", key, s)
	}
	return b, nil
}
