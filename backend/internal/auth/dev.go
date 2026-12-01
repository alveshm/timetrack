package auth

import (
	"html/template"
	"net/http"
	"strings"
)

// devTenantID é o tenant fictício das pessoas criadas no modo de desenvolvimento.
const devTenantID = "dev"

var devLoginPage = template.Must(template.New("dev-login").Parse(`<!doctype html>
<html lang="pt-BR">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Entrar (desenvolvimento) · Timetrack</title>
<style>
  :root { color-scheme: light dark; font-family: system-ui, sans-serif; }
  body { max-width: 420px; margin: 48px auto; padding: 0 16px; }
  label { display: block; margin-top: 16px; font-weight: 600; }
  input, select, button { width: 100%; box-sizing: border-box; padding: 8px; margin-top: 4px; font: inherit; }
  button { margin-top: 24px; cursor: pointer; }
  .aviso { padding: 12px; border: 1px solid #b45309; border-radius: 6px; }
</style>
</head>
<body>
<h1>Timetrack</h1>
<p class="aviso">Modo de desenvolvimento: entra sem conta Microsoft. Cada e-mail é
uma pessoa diferente; a primeira a entrar vira admin.</p>
<form method="post" action="/api/v1/auth/dev-login">
  <input type="hidden" name="return_to" value="{{.ReturnTo}}">
  <label for="email">E-mail</label>
  <input id="email" name="email" type="email" required value="dev@timetrack.local">
  <label for="name">Nome</label>
  <input id="name" name="name" value="Pessoa de Desenvolvimento">
  <label for="role">Papel</label>
  <select id="role" name="role">
    <option value="">Manter o atual (novo: membro)</option>
    <option value="member">Membro</option>
    <option value="manager">Gestor</option>
    <option value="admin">Admin</option>
  </select>
  <button type="submit">Entrar</button>
</form>
</body>
</html>`))

func (a *Auth) renderDevLogin(w http.ResponseWriter, returnTo string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = devLoginPage.Execute(w, struct{ ReturnTo string }{returnTo})
}

// handleDevLogin cria a sessão a partir do formulário. Só é registrado com
// AUTH_MODE=dev, que a configuração recusa fora de APP_ENV=development.
func (a *Auth) handleDevLogin(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "formulário inválido")
		return
	}
	email := strings.ToLower(strings.TrimSpace(r.PostForm.Get("email")))
	if email == "" || !strings.Contains(email, "@") {
		writeError(w, http.StatusBadRequest, "bad_request", "e-mail inválido")
		return
	}
	role := r.PostForm.Get("role")
	switch role {
	case "", RoleMember, RoleManager, RoleAdmin:
	default:
		writeError(w, http.StatusBadRequest, "bad_request", "papel inválido")
		return
	}
	a.startSession(w, r, Identity{
		TenantID: devTenantID,
		ObjectID: "dev:" + email,
		Email:    email,
		Name:     strings.TrimSpace(r.PostForm.Get("name")),
		Role:     role,
	}, r.PostForm.Get("return_to"))
}
