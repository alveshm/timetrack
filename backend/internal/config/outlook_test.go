package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoadOutlookDisabledWithoutApp(t *testing.T) {
	o, err := loadOutlook("http://localhost:5173", env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if o.Enabled {
		t.Fatal("sem OUTLOOK_CLIENT_ID nem ENTRA_CLIENT_ID fica desligado")
	}
	o, err = loadOutlook("https://horas.exemplo.com", env(map[string]string{
		"ENTRA_CLIENT_ID": "app", "ENTRA_CLIENT_SECRET": "s", "OUTLOOK_ENABLED": "false",
	}))
	if err != nil || o.Enabled {
		t.Fatalf("OUTLOOK_ENABLED=false desliga: %+v %v", o, err)
	}
	// Só o login Microsoft, sem TOKEN_ENCRYPTION_KEY: desligado, sem erro.
	o, err = loadOutlook("https://horas.exemplo.com", env(map[string]string{
		"ENTRA_TENANT_ID": "t", "ENTRA_CLIENT_ID": "app", "ENTRA_CLIENT_SECRET": "s",
	}))
	if err != nil || o.Enabled {
		t.Fatalf("login Microsoft sem chave: %+v %v", o, err)
	}
}

func TestLoadOutlookReusesTheLoginApp(t *testing.T) {
	o, err := loadOutlook("https://horas.exemplo.com/", env(map[string]string{
		"ENTRA_TENANT_ID":      "tenant-1",
		"ENTRA_CLIENT_ID":      "login-app",
		"ENTRA_CLIENT_SECRET":  "segredo",
		"TOKEN_ENCRYPTION_KEY": testKey,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !o.Enabled || o.ClientID != "login-app" || o.TenantID != "tenant-1" ||
		o.AuthorizeURL() != "https://login.microsoftonline.com/tenant-1/oauth2/v2.0/authorize" ||
		o.TokenURL() != "https://login.microsoftonline.com/tenant-1/oauth2/v2.0/token" ||
		o.GraphURL != "https://graph.microsoft.com/v1.0" ||
		o.CallbackURL != "https://horas.exemplo.com/api/v1/integrations/outlook/callback" ||
		o.WebhookURL != "https://horas.exemplo.com/api/v1/webhooks/msgraph" ||
		o.SyncInterval != 5*time.Minute || o.PastDays != 14 || o.FutureDays != 28 || len(o.TokenKeys) != 1 {
		t.Fatalf("config: %+v", o)
	}
}

func TestLoadOutlookOwnApp(t *testing.T) {
	o, err := loadOutlook("http://localhost:5173", env(map[string]string{
		"ENTRA_CLIENT_ID":       "login-app",
		"ENTRA_CLIENT_SECRET":   "x",
		"OUTLOOK_CLIENT_ID":     "agenda-app",
		"OUTLOOK_CLIENT_SECRET": "segredo",
		"OUTLOOK_SYNC_INTERVAL": "2m",
		"TOKEN_ENCRYPTION_KEY":  testKey,
	}))
	if err != nil {
		t.Fatal(err)
	}
	// Em http o Graph não chama o webhook: só a leitura periódica.
	if o.ClientID != "agenda-app" || o.TenantID != "organizations" || o.WebhookURL != "" || o.SyncInterval != 2*time.Minute {
		t.Fatalf("config: %+v", o)
	}
	o, err = loadOutlook("http://localhost:5173", env(map[string]string{
		"OUTLOOK_CLIENT_ID": "a", "OUTLOOK_CLIENT_SECRET": "s", "TOKEN_ENCRYPTION_KEY": testKey,
		"OUTLOOK_WEBHOOK_URL": "https://tunel.exemplo.com/api/v1/webhooks/msgraph",
	}))
	if err != nil || o.WebhookURL != "https://tunel.exemplo.com/api/v1/webhooks/msgraph" {
		t.Fatalf("webhook explícito: %+v %v", o, err)
	}
	o, err = loadOutlook("https://horas.exemplo.com", env(map[string]string{
		"OUTLOOK_CLIENT_ID": "a", "OUTLOOK_CLIENT_SECRET": "s", "TOKEN_ENCRYPTION_KEY": testKey, "OUTLOOK_WEBHOOK_URL": "off",
	}))
	if err != nil || o.WebhookURL != "" {
		t.Fatalf("webhook desligado: %+v %v", o, err)
	}
}

func TestLoadOutlookErrors(t *testing.T) {
	base := map[string]string{"OUTLOOK_CLIENT_ID": "a", "OUTLOOK_CLIENT_SECRET": "s", "TOKEN_ENCRYPTION_KEY": testKey}
	cases := map[string]map[string]string{
		"OUTLOOK_CLIENT_SECRET": {"OUTLOOK_CLIENT_SECRET": ""},
		"TOKEN_ENCRYPTION_KEY":  {"TOKEN_ENCRYPTION_KEY": ""},
		"OUTLOOK_WEBHOOK_URL":   {"OUTLOOK_WEBHOOK_URL": "http://inseguro"},
		"OUTLOOK_SYNC_INTERVAL": {"OUTLOOK_SYNC_INTERVAL": "10s"},
		"OUTLOOK_PAST_DAYS":     {"OUTLOOK_PAST_DAYS": "-1"},
		"OUTLOOK_FUTURE_DAYS":   {"OUTLOOK_FUTURE_DAYS": "0"},
		"GRAPH_API_URL":         {"GRAPH_API_URL": "graph"},
	}
	for want, over := range cases {
		vars := map[string]string{}
		for k, v := range base {
			vars[k] = v
		}
		for k, v := range over {
			vars[k] = v
		}
		if _, err := loadOutlook("https://horas.exemplo.com", env(vars)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: erro %v", want, err)
		}
	}
}
