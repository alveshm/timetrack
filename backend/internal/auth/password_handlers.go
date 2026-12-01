package auth

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/alveshm/timetrack/backend/internal/db"
)

// Bloqueio contra adivinhação de senha: depois de maxFailedLogins erros
// seguidos, o login por senha daquela conta fica travado por lockDuration.
const (
	maxFailedLogins = 5
	lockDuration    = 15 * time.Minute
	maxBodyBytes    = 16 << 10
)

type signupRequest struct {
	Email    string `json:"email"`
	Name     string `json:"name"`
	Password string `json:"password"`
}

type passwordLoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// handleSignup cria a conta com e-mail e senha e já entra com ela.
//
// POST /api/v1/auth/signup {"email","name","password"}
//
//	201  conta criada, cookie de sessão gravado
//	400  invalid_email, name_required, weak_password
//	403  domain_not_allowed
//	409  email_taken
func (a *Auth) handleSignup(w http.ResponseWriter, r *http.Request) {
	var req signupRequest
	if !a.decodeJSON(w, r, &req) {
		return
	}
	email, ok := normalizeEmail(req.Email)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_email", "informe um e-mail válido")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 200 {
		writeError(w, http.StatusBadRequest, "name_required", "informe o seu nome")
		return
	}
	if !a.signupDomainAllowed(email) {
		writeError(w, http.StatusForbidden, "domain_not_allowed",
			"o cadastro só aceita e-mails de "+strings.Join(a.cfg.SignupAllowedDomains, ", "))
		return
	}
	if err := checkPassword(req.Password, email); err != nil {
		writeError(w, http.StatusBadRequest, "weak_password", "a senha precisa ter pelo menos 8 caracteres e ser diferente do e-mail")
		return
	}
	hash, err := hashPassword(req.Password)
	if err != nil {
		a.internalError(w, r, "gerar hash da senha", err)
		return
	}
	user, err := a.prov.signup(r.Context(), email, name, hash)
	if errors.Is(err, ErrEmailTaken) {
		writeError(w, http.StatusConflict, "email_taken", "já existe uma conta com esse e-mail")
		return
	}
	if err != nil {
		a.internalError(w, r, "criar conta", err)
		return
	}
	if err := a.signIn(w, r, user, "signup"); err != nil {
		a.internalError(w, r, "criar sessão", err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

// handlePasswordLogin entra com e-mail e senha.
//
// POST /api/v1/auth/password-login {"email","password"}
//
//	204  cookie de sessão gravado
//	401  invalid_credentials (e-mail sem conta, sem senha ou senha errada: a
//	     resposta é a mesma, para não revelar quem tem conta)
//	403  inactive (só com a senha certa)
//	429  too_many_attempts (conta travada por tentativas erradas)
func (a *Auth) handlePasswordLogin(w http.ResponseWriter, r *http.Request) {
	var req passwordLoginRequest
	if !a.decodeJSON(w, r, &req) {
		return
	}
	invalid := func() {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "e-mail ou senha incorretos")
	}
	email, ok := normalizeEmail(req.Email)
	if !ok || req.Password == "" || len(req.Password) > maxPasswordBytes {
		invalid()
		return
	}

	user, err := a.q.GetUserForPasswordLogin(r.Context(), email)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		a.internalError(w, r, "ler pessoa", err)
		return
	}
	if err != nil || user.PasswordHash == nil {
		// Gasta o mesmo tempo de uma senha conferida.
		_, _ = verifyPassword(req.Password, dummyHash)
		invalid()
		return
	}
	if user.LockedUntil != nil && user.LockedUntil.After(a.now()) {
		writeError(w, http.StatusTooManyRequests, "too_many_attempts", "muitas tentativas erradas; tente de novo em alguns minutos")
		return
	}
	ok, err = verifyPassword(req.Password, *user.PasswordHash)
	if err != nil {
		a.internalError(w, r, "conferir senha", err)
		return
	}
	if !ok {
		row, err := a.q.RecordFailedLogin(r.Context(), db.RecordFailedLoginParams{
			ID: user.ID, MaxAttempts: maxFailedLogins, LockedUntil: a.now().Add(lockDuration),
		})
		if err != nil {
			a.internalError(w, r, "registrar tentativa", err)
			return
		}
		if row.FailedLogins >= maxFailedLogins {
			a.logger.WarnContext(r.Context(), "login por senha travado", "user_id", user.ID, "failed_logins", row.FailedLogins)
		}
		invalid()
		return
	}
	if !user.Active {
		writeError(w, http.StatusForbidden, "inactive", "sua conta está desativada")
		return
	}
	if err := a.q.RecordSuccessfulLogin(r.Context(), user.ID); err != nil {
		a.internalError(w, r, "registrar login", err)
		return
	}
	if err := a.signIn(w, r, user, "password"); err != nil {
		a.internalError(w, r, "criar sessão", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// decodeJSON lê o corpo JSON. Exigir application/json barra formulários de
// outros sites (o navegador não manda JSON entre sites sem CORS), o que impede
// que alguém logue a vítima na conta do atacante.
func (a *Auth) decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		writeError(w, http.StatusForbidden, "cross_site", "requisição de outro site")
		return false
	}
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "bad_request", "envie JSON (Content-Type: application/json)")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON inválido")
		return false
	}
	return true
}

func (a *Auth) signupDomainAllowed(email string) bool {
	if len(a.cfg.SignupAllowedDomains) == 0 {
		return true
	}
	domain := email[strings.LastIndexByte(email, '@')+1:]
	for _, d := range a.cfg.SignupAllowedDomains {
		if domain == d {
			return true
		}
	}
	return false
}

func (a *Auth) internalError(w http.ResponseWriter, r *http.Request, what string, err error) {
	a.logger.ErrorContext(r.Context(), "falha no login: "+what, "err", err)
	writeError(w, http.StatusInternalServerError, "internal", "erro interno")
}

// normalizeEmail aceita só um endereço simples (sem nome nem <>) e devolve em
// minúsculas.
func normalizeEmail(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || len(s) > 254 {
		return "", false
	}
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Address != s || addr.Name != "" {
		return "", false
	}
	return s, true
}
