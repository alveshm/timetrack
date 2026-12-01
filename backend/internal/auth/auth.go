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

// Rotas do login. Ficam fora do contrato OpenAPI porque são navegação do
// navegador (redirecionamentos e um formulário), não chamadas da SPA.
const (
	PathPrefix   = "/api/v1/auth/"
	pathLogin    = PathPrefix + "login"
	pathCallback = PathPrefix + "callback"
	pathDevLogin = PathPrefix + "dev-login"
	pathLogout   = PathPrefix + "logout"
)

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

// New cria o Auth. Em modo Entra, a configuração do provedor (discovery) é
// buscada no primeiro login, para a API subir mesmo com a Microsoft fora do ar.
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
	if cfg.Mode == config.AuthModeEntra {
		a.entra = &entraClient{cfg: cfg}
	}
	return a
}

// Routes registra as rotas de login no mux.
func (a *Auth) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+pathLogin, a.handleLogin)
	mux.HandleFunc("POST "+pathLogout, a.handleLogout)
	switch a.cfg.Mode {
	case config.AuthModeEntra:
		mux.HandleFunc("GET "+pathCallback, a.handleCallback)
	case config.AuthModeDev:
		mux.HandleFunc("POST "+pathDevLogin, a.handleDevLogin)
	}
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
	return !strings.HasPrefix(path, PathPrefix)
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

// startSession cria a sessão da pessoa, grava o cookie e volta para a SPA.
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
	token, _, err := a.newSession(r.Context(), user.ID, r.UserAgent())
	if err != nil {
		a.loginFailed(w, r, "internal", err)
		return
	}
	a.logger.InfoContext(r.Context(), "login", "user_id", user.ID, "organization_id", user.OrganizationID, "role", user.Role)
	a.setSessionCookie(w, token)
	http.Redirect(w, r, safeReturnTo(returnTo), http.StatusSeeOther)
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
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": msg})
}
