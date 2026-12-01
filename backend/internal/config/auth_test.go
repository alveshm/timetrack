package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoadAuthDevModeByDefaultInDevelopment(t *testing.T) {
	a, err := loadAuth("development", env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if a.Mode != AuthModeDev || a.CookieSecure || a.PublicURL != "http://localhost:5173" {
		t.Fatalf("padrões inesperados: %+v", a)
	}
	if a.SessionIdleTimeout != 12*time.Hour || a.SessionMaxAge != 7*24*time.Hour {
		t.Fatalf("durações: %+v", a)
	}
	if a.CallbackURL() != "http://localhost:5173/api/v1/auth/callback" {
		t.Fatalf("callback = %s", a.CallbackURL())
	}
}

func TestLoadAuthEntra(t *testing.T) {
	a, err := loadAuth("staging", env(map[string]string{
		"PUBLIC_URL":          "https://horas.exemplo.com/",
		"ENTRA_TENANT_ID":     "11111111-2222-3333-4444-555555555555",
		"ENTRA_CLIENT_ID":     "app",
		"ENTRA_CLIENT_SECRET": "segredo",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if a.Mode != AuthModeEntra || !a.CookieSecure {
		t.Fatalf("config: %+v", a)
	}
	if a.Issuer() != "https://login.microsoftonline.com/11111111-2222-3333-4444-555555555555/v2.0" {
		t.Fatalf("issuer = %s", a.Issuer())
	}
	if a.CallbackURL() != "https://horas.exemplo.com/api/v1/auth/callback" {
		t.Fatalf("callback = %s", a.CallbackURL())
	}
}

func TestLoadAuthRejects(t *testing.T) {
	entra := map[string]string{
		"PUBLIC_URL":          "https://horas.exemplo.com",
		"ENTRA_TENANT_ID":     "tid",
		"ENTRA_CLIENT_ID":     "app",
		"ENTRA_CLIENT_SECRET": "segredo",
	}
	with := func(kv ...string) map[string]string {
		m := map[string]string{}
		for k, v := range entra {
			m[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	cases := []struct {
		name, appEnv string
		vars         map[string]string
		want         string
	}{
		{"sem Entra fora de dev", "staging", nil, "login não configurado"},
		{"dev em homologação", "staging", map[string]string{"AUTH_MODE": "dev"}, "só é aceito"},
		{"sem segredo", "staging", with("ENTRA_CLIENT_SECRET", " "), "ENTRA_CLIENT_SECRET"},
		{"tenant common", "staging", with("ENTRA_TENANT_ID", "common"), "id do tenant"},
		{"http fora de dev", "staging", with("PUBLIC_URL", "http://horas.exemplo.com"), "https"},
		{"modo desconhecido", "development", map[string]string{"AUTH_MODE": "saml"}, "AUTH_MODE inválido"},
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
