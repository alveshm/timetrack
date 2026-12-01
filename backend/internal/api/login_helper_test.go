package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// testPassword é a senha das contas criadas nos testes.
const testPassword = "senha-de-teste"

// signInForTest entra com e-mail e senha no cliente: cria a conta na primeira
// vez (o cadastro já entra) e, se ela já existe, faz o login.
func signInForTest(t *testing.T, c *http.Client, baseURL, email string) {
	t.Helper()
	post := func(path string, body map[string]string) int {
		raw, _ := json.Marshal(body)
		res, err := c.Post(baseURL+path, "application/json", strings.NewReader(string(raw)))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	switch status := post("/api/v1/auth/signup", map[string]string{"email": email, "name": email, "password": testPassword}); status {
	case http.StatusCreated:
		return
	case http.StatusConflict:
		if status := post("/api/v1/auth/password-login", map[string]string{"email": email, "password": testPassword}); status != http.StatusNoContent {
			t.Fatalf("login de %s: status %d", email, status)
		}
	default:
		t.Fatalf("cadastro de %s: status %d", email, status)
	}
}
