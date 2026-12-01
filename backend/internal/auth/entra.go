package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/alveshm/timetrack/backend/internal/config"
	"github.com/alveshm/timetrack/backend/internal/db"
)

const (
	loginRequestTTL = 10 * time.Minute
	// loginCookie liga o pedido de login ao navegador que o começou. Sem isso,
	// alguém poderia mandar a vítima ao callback com o state de outra pessoa.
	loginCookie = "timetrack_login"
)

// entraClient busca a configuração OIDC do tenant uma vez e guarda.
type entraClient struct {
	cfg config.Auth

	mu       sync.Mutex
	oauth    *oauth2.Config
	verifier *oidc.IDTokenVerifier
}

func (e *entraClient) setup(ctx context.Context) (*oauth2.Config, *oidc.IDTokenVerifier, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.oauth != nil {
		return e.oauth, e.verifier, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	provider, err := oidc.NewProvider(ctx, e.cfg.Issuer())
	if err != nil {
		return nil, nil, fmt.Errorf("discovery do Entra ID em %s: %w", e.cfg.Issuer(), err)
	}
	e.oauth = &oauth2.Config{
		ClientID:     e.cfg.EntraClientID,
		ClientSecret: e.cfg.EntraClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  e.cfg.CallbackURL(),
		// User.Read e Calendars.Read (M14) entram quando forem usados.
		Scopes: []string{oidc.ScopeOpenID, "profile", "email"},
	}
	e.verifier = provider.Verifier(&oidc.Config{ClientID: e.cfg.EntraClientID})
	return e.oauth, e.verifier, nil
}

// entraClaims são os claims do ID token v2.0 do Entra ID que usamos.
type entraClaims struct {
	ObjectID          string   `json:"oid"`
	TenantID          string   `json:"tid"`
	Email             string   `json:"email"`
	PreferredUsername string   `json:"preferred_username"`
	Name              string   `json:"name"`
	Nonce             string   `json:"nonce"`
	Roles             []string `json:"roles"`
}

// handleLogin começa o login. Em modo dev mostra o formulário; em modo Entra
// redireciona para a Microsoft com Authorization Code + PKCE.
func (a *Auth) handleLogin(w http.ResponseWriter, r *http.Request) {
	returnTo := safeReturnTo(r.URL.Query().Get("return_to"))
	if a.cfg.Mode == config.AuthModeDev {
		a.renderDevLogin(w, returnTo)
		return
	}

	oauthCfg, _, err := a.entra.setup(r.Context())
	if err != nil {
		a.loginFailed(w, r, "provider", err)
		return
	}
	state, nonce, verifier := randomToken(), randomToken(), oauth2.GenerateVerifier()
	err = a.q.CreateLoginRequest(r.Context(), db.CreateLoginRequestParams{
		State:        state,
		Nonce:        nonce,
		CodeVerifier: verifier,
		ReturnTo:     returnTo,
		ExpiresAt:    a.now().Add(loginRequestTTL),
	})
	if err != nil {
		a.loginFailed(w, r, "internal", err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     loginCookie,
		Value:    state,
		Path:     PathPrefix,
		MaxAge:   int(loginRequestTTL.Seconds()),
		HttpOnly: true,
		Secure:   a.cfg.CookieSecure,
		// Lax: o cookie volta no redirecionamento (GET) da Microsoft para o callback.
		SameSite: http.SameSiteLaxMode,
	})
	url := oauthCfg.AuthCodeURL(state,
		oidc.Nonce(nonce),
		oauth2.S256ChallengeOption(verifier),
		// Deixa escolher a conta, útil para quem tem mais de uma.
		oauth2.SetAuthURLParam("prompt", "select_account"),
	)
	http.Redirect(w, r, url, http.StatusFound)
}

// handleCallback recebe o código da Microsoft, valida o ID token e cria a sessão.
func (a *Auth) handleCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	http.SetCookie(w, &http.Cookie{Name: loginCookie, Path: PathPrefix, MaxAge: -1, HttpOnly: true, Secure: a.cfg.CookieSecure})

	if e := q.Get("error"); e != "" {
		code := "provider"
		if e == "access_denied" {
			code = "denied"
		}
		a.loginFailed(w, r, code, fmt.Errorf("entra: %s: %s", e, q.Get("error_description")))
		return
	}
	state := q.Get("state")
	c, err := r.Cookie(loginCookie)
	if state == "" || err != nil || c.Value != state {
		a.loginFailed(w, r, "state", errors.New("state ausente ou diferente do cookie"))
		return
	}
	req, err := a.q.TakeLoginRequest(r.Context(), state)
	if err != nil {
		a.loginFailed(w, r, "expired", fmt.Errorf("pedido de login não encontrado ou expirado: %w", err))
		return
	}

	oauthCfg, verifier, err := a.entra.setup(r.Context())
	if err != nil {
		a.loginFailed(w, r, "provider", err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	tok, err := oauthCfg.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(req.CodeVerifier))
	if err != nil {
		a.loginFailed(w, r, "provider", fmt.Errorf("trocar o código: %w", err))
		return
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok || raw == "" {
		a.loginFailed(w, r, "provider", errors.New("resposta sem id_token"))
		return
	}
	idToken, err := verifier.Verify(ctx, raw)
	if err != nil {
		a.loginFailed(w, r, "token", fmt.Errorf("ID token inválido: %w", err))
		return
	}
	var claims entraClaims
	if err := idToken.Claims(&claims); err != nil {
		a.loginFailed(w, r, "token", err)
		return
	}
	if claims.Nonce != req.Nonce {
		a.loginFailed(w, r, "token", errors.New("nonce diferente do pedido"))
		return
	}
	// O emissor já é do tenant configurado; conferir o tid é uma segunda trava.
	if claims.TenantID != a.cfg.EntraTenantID {
		a.loginFailed(w, r, "tenant", fmt.Errorf("tid %q não é o tenant configurado", claims.TenantID))
		return
	}
	email := claims.Email
	if email == "" {
		email = claims.PreferredUsername
	}
	a.startSession(w, r, Identity{
		TenantID: claims.TenantID,
		ObjectID: claims.ObjectID,
		Email:    email,
		Name:     claims.Name,
		Role:     RoleFromClaims(claims.Roles),
	}, req.ReturnTo)
}
