package outlook

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
)

const oauthRequestTTL = 10 * time.Minute

// Routes registra a conexão (exige sessão) e o webhook do Graph (público).
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+ConnectPath, s.handleConnect)
	mux.HandleFunc("GET "+callbackPath, s.handleCallback)
	mux.HandleFunc("POST "+WebhookPath, s.handleWebhook)
}

// handleConnect manda a pessoa para a tela de consentimento da Microsoft. O
// state fica gravado ligado à pessoa: o callback só aceita a mesma sessão.
func (s *Service) handleConnect(w http.ResponseWriter, r *http.Request) {
	returnTo := safeReturnTo(r.URL.Query().Get("return_to"))
	p, ok := auth.FromContext(r.Context())
	if !ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if !s.cfg.Enabled {
		s.fail(w, r, returnTo, "not_configured", ErrNotConfigured)
		return
	}
	state, err := randomString()
	if err != nil {
		s.fail(w, r, returnTo, "internal", err)
		return
	}
	if err := s.q.CreateOAuthRequest(r.Context(), db.CreateOAuthRequestParams{
		State:     state,
		UserID:    p.UserID,
		Provider:  Provider,
		ReturnTo:  returnTo,
		ExpiresAt: s.now().Add(oauthRequestTTL),
	}); err != nil {
		s.fail(w, r, returnTo, "internal", err)
		return
	}
	u := s.oauth.AuthCodeURL(state,
		oauth2.SetAuthURLParam("response_mode", "query"),
		oauth2.SetAuthURLParam("prompt", "select_account"),
	)
	http.Redirect(w, r, u, http.StatusSeeOther)
}

// handleCallback recebe a volta da Microsoft: troca o código pelos tokens, lê
// a conta da pessoa no Graph e grava tudo. A primeira leitura da agenda fica
// pedida para o worker.
func (s *Service) handleCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p, ok := auth.FromContext(ctx)
	if !ok || !s.cfg.Enabled {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	query := r.URL.Query()
	req, err := s.q.TakeOAuthRequest(ctx, query.Get("state"))
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (req.UserID != p.UserID || req.Provider != Provider)) {
		s.fail(w, r, "/", "state", errors.New("state desconhecido, vencido ou de outra pessoa"))
		return
	}
	if err != nil {
		s.fail(w, r, "/", "internal", err)
		return
	}
	returnTo := req.ReturnTo
	if e := query.Get("error"); e != "" {
		code := "provider"
		if e == "access_denied" {
			code = "denied"
		}
		s.fail(w, r, returnTo, code, fmt.Errorf("microsoft: %s: %s", e, firstLine(query.Get("error_description"))))
		return
	}

	octx := context.WithValue(ctx, oauth2.HTTPClient, s.http)
	tok, err := s.oauth.Exchange(octx, query.Get("code"))
	if err != nil {
		s.fail(w, r, returnTo, "provider", fmt.Errorf("trocar o código: %w", err))
		return
	}
	cl := &graphClient{svc: s, userID: p.UserID, token: tok.AccessToken, noRefresh: true}
	var me struct {
		ID                string `json:"id"`
		DisplayName       string `json:"displayName"`
		Mail              string `json:"mail"`
		UserPrincipalName string `json:"userPrincipalName"`
	}
	if err := cl.do(ctx, http.MethodGet, "/me?$select=id,displayName,mail,userPrincipalName", nil, &me); err != nil || me.ID == "" {
		if err == nil {
			err = errors.New("graph: /me sem id")
		}
		s.fail(w, r, returnTo, "provider", err)
		return
	}
	email := me.Mail
	if email == "" {
		email = me.UserPrincipalName
	}
	if err := s.save(ctx, p, me.ID, me.DisplayName, email, tok); err != nil {
		s.fail(w, r, returnTo, "internal", err)
		return
	}
	s.logger.InfoContext(ctx, "outlook conectado", "user_id", p.UserID)
	http.Redirect(w, r, withParam(returnTo, "outlook", "connected"), http.StatusSeeOther)
}

// save grava a conexão e o estado da leitura numa transação. Na conexão do
// Outlook, site_id é o tenant configurado e site_name guarda o e-mail da conta.
func (s *Service) save(ctx context.Context, p auth.Principal, accountID, name, email string, tok *oauth2.Token) error {
	accessEnc, err := s.seal(p.UserID, "access", tok.AccessToken)
	if err != nil {
		return err
	}
	refreshEnc, err := s.seal(p.UserID, "refresh", tok.RefreshToken)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // depois do Commit não faz nada
	q := s.q.WithTx(tx)
	conn, err := q.UpsertIntegrationConnection(ctx, db.UpsertIntegrationConnectionParams{
		OrganizationID:    p.OrganizationID,
		UserID:            p.UserID,
		Provider:          Provider,
		ExternalAccountID: accountID,
		DisplayName:       name,
		SiteID:            s.cfg.TenantID,
		SiteUrl:           "https://outlook.office.com",
		SiteName:          email,
		Scopes:            grantedScopes(tok),
		AccessTokenEnc:    accessEnc,
		RefreshTokenEnc:   refreshEnc,
		AccessExpiresAt:   expiryOf(tok, s.now()),
	})
	if err != nil {
		return err
	}
	if err := q.UpsertOutlookCalendar(ctx, db.UpsertOutlookCalendarParams{UserID: p.UserID, ConnectionID: conn.ID}); err != nil {
		return err
	}
	if err := audit(ctx, q, p, conn.ID, "connect", mustJSON(map[string]string{"account": email})); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func grantedScopes(tok *oauth2.Token) []string {
	if s, ok := tok.Extra("scope").(string); ok && s != "" {
		return strings.Fields(s)
	}
	return nil
}

// fail volta para a SPA com ?outlook_error=<código>, que a tela traduz.
func (s *Service) fail(w http.ResponseWriter, r *http.Request, returnTo, code string, err error) {
	level := slog.LevelWarn
	if code == "internal" {
		level = slog.LevelError
	}
	s.logger.Log(r.Context(), level, "conexão com o outlook falhou", "code", code, "err", err)
	http.Redirect(w, r, withParam(returnTo, "outlook_error", code), http.StatusSeeOther)
}

// safeReturnTo aceita só caminhos do próprio site (igual ao do login).
func safeReturnTo(s string) string {
	if s == "" || s[0] != '/' || strings.HasPrefix(s, "//") || strings.HasPrefix(s, "/\\") ||
		strings.HasPrefix(s, "/api/") || strings.ContainsAny(s, "\r\n") {
		return "/"
	}
	return s
}

func withParam(path, key, value string) string {
	u, err := url.Parse(path)
	if err != nil {
		return "/?" + key + "=" + url.QueryEscape(value)
	}
	q := u.Query()
	q.Set(key, value)
	u.RawQuery = q.Encode()
	return u.String()
}

func randomString() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
