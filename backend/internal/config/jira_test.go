package config

import (
	"strings"
	"testing"
)

const testKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // 32 bytes

func TestLoadJiraDisabledWithoutClientID(t *testing.T) {
	j, err := loadJira("http://localhost:5173", env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if j.Enabled {
		t.Fatal("sem JIRA_CLIENT_ID a integração fica desligada")
	}
	if j.CallbackURL != "http://localhost:5173/api/v1/integrations/jira/callback" {
		t.Fatalf("callback = %s", j.CallbackURL)
	}
}

func TestLoadJira(t *testing.T) {
	j, err := loadJira("https://horas.exemplo.com", env(map[string]string{
		"JIRA_CLIENT_ID":           "app",
		"JIRA_CLIENT_SECRET":       "segredo",
		"JIRA_SITE_URL":            "https://empresa.atlassian.net/",
		"TOKEN_ENCRYPTION_KEY":     testKey,
		"TOKEN_ENCRYPTION_KEY_OLD": testKey,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !j.Enabled || j.AuthURL != "https://auth.atlassian.com" || j.APIURL != "https://api.atlassian.com" ||
		j.SiteURL != "https://empresa.atlassian.net" || len(j.TokenKeys) != 2 || j.RateLimit != 5 || j.RateBurst != 10 {
		t.Fatalf("config: %+v", j)
	}
}

func TestLoadJiraErrors(t *testing.T) {
	base := map[string]string{"JIRA_CLIENT_ID": "app", "JIRA_CLIENT_SECRET": "s", "TOKEN_ENCRYPTION_KEY": testKey}
	cases := map[string]struct {
		set  map[string]string
		want string
	}{
		"sem segredo":   {map[string]string{"JIRA_CLIENT_SECRET": ""}, "JIRA_CLIENT_SECRET"},
		"sem chave":     {map[string]string{"TOKEN_ENCRYPTION_KEY": ""}, "TOKEN_ENCRYPTION_KEY"},
		"chave curta":   {map[string]string{"TOKEN_ENCRYPTION_KEY": "YWJj"}, "TOKEN_ENCRYPTION_KEY"},
		"site inválido": {map[string]string{"JIRA_SITE_URL": "empresa"}, "JIRA_SITE_URL"},
		"taxa zero":     {map[string]string{"JIRA_RATE_LIMIT": "0"}, "JIRA_RATE_LIMIT"},
		"rajada":        {map[string]string{"JIRA_RATE_BURST": "x"}, "JIRA_RATE_BURST"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			m := map[string]string{}
			for k, v := range base {
				m[k] = v
			}
			for k, v := range c.set {
				m[k] = v
			}
			_, err := loadJira("http://localhost:5173", env(m))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, quer menção a %s", err, c.want)
			}
		})
	}
}
