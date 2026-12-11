package auth

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alveshm/timetrack/backend/internal/config"
	"github.com/alveshm/timetrack/backend/internal/db"
)

// Rotas do login. Ficam fora do contrato OpenAPI porque gravam e apagam o
// cookie de sessão e, no caso da Microsoft, são navegação do navegador.
// Estão descritas em docs/login.md.
const (
	PathPrefix        = "/api/v1/auth/"
	pathMethods       = PathPrefix + "methods"
	pathLogin         = PathPrefix + "login"
	pathCallback      = PathPrefix + "callback"
	pathSignup        = PathPrefix + "signup"
	pathPasswordLogin = PathPrefix + "password-login"
	pathLogout        = PathPrefix + "logout"
)

// WebhookPrefix é onde ficam os webhooks de sistemas externos (o do Microsoft
// Graph, M14). Respondem sem sessão: cada webhook confere o próprio segredo.
const WebhookPrefix = "/api/v1/webhooks/"

// CSRFHeader é o cabeçalho com o token anti-CSRF da sessão.
const CSRFHeader = "X-CSRF-Token"

// publicPaths são as rotas da API que respondem sem sessão.
var publicPaths = map[string]bool{
	"/api/v1/health":       true,
	"/api/v1/version":      true,
	"/api/v1/openapi.json": true,
}

// Auth junta login, sessões e o middleware que protege a API.
type Auth struct {
	cfg    config.Auth
	logger *slog.Logger
	q      *db.Queries
	prov   provisioner
	entra  *entraClient
	now    func() time.Time
}

// New cria o Auth. Com o login Microsoft ligado, a configuração do provedor
// (discovery) é buscada no primeiro login, para a API subir mesmo com a
// Microsoft fora do ar.
func New(cfg config.Auth, pool *pgxpool.Pool, logger *slog.Logger) *Auth {
	a := &Auth{
		cfg:    cfg,
		logger: logger,
		q:      db.New(pool),
		prov: provisioner{
			pool:            pool,
			orgName:         cfg.DefaultOrganizationName,
			defaultTimezone: "America/Sao_Paulo",
		},
		now: time.Now,
	}
	if cfg.MicrosoftLogin() {
		a.entra = &entraClient{cfg: cfg}
	}
	return a
}

// Routes registra as rotas de login no mux. Só existem as rotas dos jeitos de
// entrar que estão ligados.
func (a *Auth) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+pathMethods, a.handleMethods)
	mux.HandleFunc("POST "+pathLogout, a.handleLogout)
	if a.cfg.MicrosoftLogin() {
		mux.HandleFunc("GET "+pathLogin, a.handleLogin)
		mux.HandleFunc("GET "+pathCallback, a.handleCallback)
	}
	if a.cfg.PasswordLogin {
		mux.HandleFunc("POST "+pathPasswordLogin, a.handlePasswordLogin)
	}
	if a.cfg.SignupEnabled {
		mux.HandleFunc("POST "+pathSignup, a.handleSignup)
	}
}

// Methods diz à tela de login quais jeitos de entrar estão ligados.
type Methods struct {
	Microsoft bool `json:"microsoft"`
	Password  bool `json:"password"`
	Signup    bool `json:"signup"`
	// SignupDomains limita o cadastro a e-mails desses domínios; vazio aceita qualquer um.
	SignupDomains []string `json:"signupDomains"`
}

func (a *Auth) handleMethods(w http.ResponseWriter, _ *http.Request) {
	domains := a.cfg.SignupAllowedDomains
	if domains == nil {
		domains = []string{}
	}
	writeJSON(w, http.StatusOK, Methods{
		Microsoft:     a.cfg.MicrosoftLogin(),
		Password:      a.cfg.PasswordLogin,
		Signup:        a.cfg.SignupEnabled,
		SignupDomains: domains,
	})
}

// Middleware põe a pessoa da sessão no contexto. Nas rotas protegidas (tudo
// em /api/v1 que não é público nem login) responde 401 sem sessão e 403 quando
// uma requisição que altera dados não traz o token anti-CSRF certo.
func (a *Auth) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		protected := isProtected(r.URL.Path)
		p, err := a.principalFromRequest(r)
		switch {
		case err == nil:
			r = r.WithContext(WithPrincipal(r.Context(), p))
		case !protected:
			// Rota pública: segue sem pessoa, mesmo se o banco falhou.
		case errors.Is(err, ErrNoSession):
			writeError(w, http.StatusUnauthorized, "unauthenticated", "faça login para continuar")
			return
		default:
			a.logger.ErrorContext(r.Context(), "falha ao ler a sessão", "err", err)
			writeError(w, http.StatusInternalServerError, "internal", "erro interno")
			return
		}
		if protected && !safeMethod(r.Method) && !validCSRF(r, p) {
			writeError(w, http.StatusForbidden, "csrf", "token anti-CSRF ausente ou inválido")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isProtected(path string) bool {
	if !strings.HasPrefix(path, "/api/v1/") || publicPaths[path] {
		return false
	}
	return !strings.HasPrefix(path, PathPrefix) && !strings.HasPrefix(path, WebhookPrefix)
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

func validCSRF(r *http.Request, p Principal) bool {
	got := r.Header.Get(CSRFHeader)
	return got != "" && p.CSRFToken != "" && subtle.ConstantTimeCompare([]byte(got), []byte(p.CSRFToken)) == 1
}

// handleLogout encerra a sessão. Pede o token anti-CSRF para que outro site
// não consiga deslogar a pessoa. Sem sessão, só apaga o cookie.
func (a *Auth) handleLogout(w http.ResponseWriter, r *http.Request) {
	p, err := a.principalFromRequest(r)
	switch {
	case errors.Is(err, ErrNoSession):
	case err != nil:
		a.logger.ErrorContext(r.Context(), "falha ao ler a sessão", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "erro interno")
		return
	case !validCSRF(r, p):
		writeError(w, http.StatusForbidden, "csrf", "token anti-CSRF ausente ou inválido")
		return
	default:
		if err := a.q.DeleteSession(r.Context(), p.SessionID); err != nil {
			a.logger.ErrorContext(r.Context(), "falha ao apagar a sessão", "err", err)
			writeError(w, http.StatusInternalServerError, "internal", "erro interno")
			return
		}
	}
	a.clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

// startSession cria a sessão da pessoa que entrou pela Microsoft, grava o
// cookie e volta para a SPA.
func (a *Auth) startSession(w http.ResponseWriter, r *http.Request, id Identity, returnTo string) {
	user, err := a.prov.provision(r.Context(), id)
	switch {
	case errors.Is(err, ErrUserInactive):
		a.loginFailed(w, r, "inactive", err)
		return
	case errors.Is(err, ErrEmailTaken):
		a.loginFailed(w, r, "email_taken", err)
		return
	case err != nil:
		a.loginFailed(w, r, "internal", err)
		return
	}
	if err := a.signIn(w, r, user, "microsoft"); err != nil {
		a.loginFailed(w, r, "internal", err)
		return
	}
	http.Redirect(w, r, safeReturnTo(returnTo), http.StatusSeeOther)
}

// signIn cria a sessão e grava o cookie. Se o navegador já tinha uma sessão
// (de outra pessoa, por exemplo), ela é encerrada.
func (a *Auth) signIn(w http.ResponseWriter, r *http.Request, user db.User, method string) error {
	if old, err := a.principalFromRequest(r); err == nil {
		if err := a.q.DeleteSession(r.Context(), old.SessionID); err != nil {
			return err
		}
	}
	token, _, err := a.newSession(r.Context(), user.ID, r.UserAgent())
	if err != nil {
		return err
	}
	a.logger.InfoContext(r.Context(), "login", "method", method,
		"user_id", user.ID, "organization_id", user.OrganizationID, "role", user.Role)
	a.setSessionCookie(w, token)
	return nil
}

// loginFailed volta para a SPA com um código que ela traduz numa mensagem.
func (a *Auth) loginFailed(w http.ResponseWriter, r *http.Request, code string, err error) {
	level := slog.LevelWarn
	if code == "internal" {
		level = slog.LevelError
	}
	a.logger.Log(r.Context(), level, "login falhou", "code", code, "err", err)
	http.Redirect(w, r, "/?login_error="+code, http.StatusSeeOther)
}

// safeReturnTo aceita só caminhos do próprio site, para o login não virar um
// redirecionador aberto ("//outro.site" e "/\outro.site" são de outro host).
func safeReturnTo(s string) string {
	if s == "" || s[0] != '/' || strings.HasPrefix(s, "//") || strings.HasPrefix(s, "/\\") ||
		strings.HasPrefix(s, PathPrefix) || strings.ContainsAny(s, "\r\n") {
		return "/"
	}
	return s
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"code": code, "message": msg})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
