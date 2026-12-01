package config

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLoadAuthDefaults(t *testing.T) {
	a, err := loadAuth("development", env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !a.PasswordLogin || !a.SignupEnabled || a.MicrosoftLogin() || a.CookieSecure || a.PublicURL != "http://localhost:5173" {
		t.Fatalf("padrões inesperados: %+v", a)
	}
	if a.SessionIdleTimeout != 12*time.Hour || a.SessionMaxAge != 7*24*time.Hour {
		t.Fatalf("durações: %+v", a)
	}
}

func TestLoadAuthPasswordOnlyInStaging(t *testing.T) {
	a, err := loadAuth("staging", env(map[string]string{
		"PUBLIC_URL":             "https://horas.exemplo.com",
		"SIGNUP_ALLOWED_DOMAINS": " Empresa.com.br, @filial.com ",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !a.CookieSecure || a.MicrosoftLogin() || !slices.Equal(a.SignupAllowedDomains, []string{"empresa.com.br", "filial.com"}) {
		t.Fatalf("config: %+v", a)
	}
}

func TestLoadAuthEntra(t *testing.T) {
	a, err := loadAuth("staging", env(map[string]string{
		"PUBLIC_URL":          "https://horas.exemplo.com/",
		"ENTRA_TENANT_ID":     "11111111-2222-3333-4444-555555555555",
		"ENTRA_CLIENT_ID":     "app",
		"ENTRA_CLIENT_SECRET": "segredo",
		"PASSWORD_LOGIN":      "false",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !a.MicrosoftLogin() || a.PasswordLogin || a.SignupEnabled || !a.CookieSecure {
		t.Fatalf("config: %+v", a)
	}
	if a.Issuer() != "https://login.microsoftonline.com/11111111-2222-3333-4444-555555555555/v2.0" {
		t.Fatalf("issuer = %s", a.Issuer())
	}
	if a.CallbackURL() != "https://horas.exemplo.com/api/v1/auth/callback" {
		t.Fatalf("callback = %s", a.CallbackURL())
	}
}

func TestLoadAuthAllowsHTTPLocalhostOutsideDevelopment(t *testing.T) {
	a, err := loadAuth("staging", env(map[string]string{"PUBLIC_URL": "http://localhost:8088"}))
	if err != nil {
		t.Fatal(err)
	}
	if a.CookieSecure {
		t.Fatal("cookie Secure em http")
	}
}

func TestLoadAuthRejects(t *testing.T) {
	cases := []struct {
		name, appEnv string
		vars         map[string]string
		want         string
	}{
		{"Entra incompleto", "development", map[string]string{"ENTRA_CLIENT_ID": "app"}, "falta ENTRA_CLIENT_SECRET, ENTRA_TENANT_ID"},
		{"tenant common", "development", map[string]string{"ENTRA_TENANT_ID": "common", "ENTRA_CLIENT_ID": "a", "ENTRA_CLIENT_SECRET": "s"}, "id do tenant"},
		{"nenhum login", "development", map[string]string{"PASSWORD_LOGIN": "false"}, "nenhum login"},
		{"booleano inválido", "development", map[string]string{"SIGNUP_ENABLED": "talvez"}, "SIGNUP_ENABLED"},
		{"http fora de dev", "staging", map[string]string{"PUBLIC_URL": "http://horas.exemplo.com"}, "https"},
		{"sessão máxima menor", "development", map[string]string{"SESSION_IDLE_TIMEOUT": "2h", "SESSION_MAX_AGE": "1h"}, "SESSION_MAX_AGE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := loadAuth(c.appEnv, env(c.vars))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("erro = %v, esperava conter %q", err, c.want)
			}
		})
	}
}
