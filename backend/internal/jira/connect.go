package jira

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/oauth2"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
)

// Rotas da conexão. Ficam fora do contrato OpenAPI porque são navegação do
// navegador (redirecionamentos para a Atlassian e de volta), como o login.
const (
	callbackPath    = "/api/v1/integrations/jira/callback"
	oauthRequestTTL = 10 * time.Minute
)

// Routes registra as rotas de conexão. As duas exigem sessão (o middleware de
// auth responde 401 antes).
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+ConnectPath, s.handleConnect)
	mux.HandleFunc("GET "+callbackPath, s.handleCallback)
}

// handleConnect manda a pessoa para a tela de consentimento da Atlassian. O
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
		oauth2.SetAuthURLParam("audience", "api.atlassian.com"),
		oauth2.SetAuthURLParam("prompt", "consent"),
	)
	http.Redirect(w, r, u, http.StatusSeeOther)
}

// handleCallback recebe a volta da Atlassian: troca o código pelos tokens,
// escolhe o site Jira, lê a conta da pessoa e grava tudo.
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
		s.fail(w, r, returnTo, code, fmt.Errorf("atlassian: %s: %s", e, query.Get("error_description")))
		return
	}

	octx := context.WithValue(ctx, oauth2.HTTPClient, s.http)
	tok, err := s.oauth.Exchange(octx, query.Get("code"))
	if err != nil {
		s.fail(w, r, returnTo, "provider", fmt.Errorf("trocar o código: %w", err))
		return
	}

	sites, err := s.accessibleResources(ctx, tok.AccessToken)
	if err != nil {
		s.fail(w, r, returnTo, "provider", err)
		return
	}
	org, err := s.q.GetOrganization(ctx, p.OrganizationID)
	if err != nil {
		s.fail(w, r, returnTo, "internal", err)
		return
	}
	site, code := s.pickSite(sites, org.JiraCloudID)
	if code != "" {
		s.fail(w, r, returnTo, code, fmt.Errorf("escolha do site: %s (%d sites)", code, len(sites)))
		return
	}
	me, err := s.atlassianMe(ctx, tok.AccessToken)
	if err != nil {
		s.fail(w, r, returnTo, "provider", err)
		return
	}

	if code, err := s.save(ctx, p, site, me, tok); err != nil {
		s.fail(w, r, returnTo, code, err)
		return
	}
	s.logger.InfoContext(ctx, "jira conectado", "user_id", p.UserID, "site", site.URL)
	http.Redirect(w, r, withParam(returnTo, "jira", "connected"), http.StatusSeeOther)
}

// save grava a conexão numa transação: liga a organização ao site (na primeira
// conexão), a pessoa à conta Atlassian e guarda os tokens cifrados. Devolve o
// código de erro para a SPA.
func (s *Service) save(ctx context.Context, p auth.Principal, site resource, me atlassianUser, tok *oauth2.Token) (string, error) {
	accessEnc, err := s.seal(p.UserID, "access", tok.AccessToken)
	if err != nil {
		return "internal", err
	}
	refreshEnc, err := s.seal(p.UserID, "refresh", tok.RefreshToken)
	if err != nil {
		return "internal", err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "internal", err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // depois do Commit não faz nada
	q := s.q.WithTx(tx)

	siteID, err := q.SetOrganizationJiraSite(ctx, db.SetOrganizationJiraSiteParams{ID: p.OrganizationID, JiraCloudID: &site.ID})
	if isUniqueViolation(err) {
		return "site_taken", fmt.Errorf("o site %s já está ligado a outra organização: %w", site.URL, err)
	}
	if err != nil {
		return "internal", err
	}
	if siteID == nil || *siteID != site.ID {
		return "wrong_site", fmt.Errorf("a organização já usa outro site Jira")
	}
	accountID := me.AccountID
	if err := q.SetUserJiraAccount(ctx, db.SetUserJiraAccountParams{ID: p.UserID, JiraAccountID: &accountID}); err != nil {
		if isUniqueViolation(err) {
			return "account_taken", fmt.Errorf("a conta Atlassian %s já está ligada a outra pessoa: %w", me.AccountID, err)
		}
		return "internal", err
	}
	conn, err := q.UpsertIntegrationConnection(ctx, db.UpsertIntegrationConnectionParams{
		OrganizationID:    p.OrganizationID,
		UserID:            p.UserID,
		Provider:          Provider,
		ExternalAccountID: me.AccountID,
		DisplayName:       me.Name,
		SiteID:            site.ID,
		SiteUrl:           site.URL,
		SiteName:          site.Name,
		Scopes:            grantedScopes(tok, site),
		AccessTokenEnc:    accessEnc,
		RefreshTokenEnc:   refreshEnc,
		AccessExpiresAt:   expiryOf(tok, s.now()),
	})
	if err != nil {
		return "internal", err
	}
	diff, _ := json.Marshal(map[string]string{"site": site.URL, "account_id": me.AccountID})
	if err := audit(ctx, q, p, conn.ID, "connect", diff); err != nil {
		return "internal", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "internal", err
	}
	return "", nil
}

// resource é um site que o token alcança (GET /oauth/token/accessible-resources).
type resource struct {
	ID     string   `json:"id"`
	URL    string   `json:"url"`
	Name   string   `json:"name"`
	Scopes []string `json:"scopes"`
}

// pickSite escolhe o site Jira: o que a organização já usa; senão o de
// JIRA_SITE_URL; senão o único disponível. Devolve um código de erro para a
// SPA quando não dá para escolher.
func (s *Service) pickSite(all []resource, orgSite *string) (resource, string) {
	var sites []resource
	for _, r := range all {
		if slices.Contains(r.Scopes, "read:jira-work") {
			sites = append(sites, r)
		}
	}
	if len(sites) == 0 {
		return resource{}, "no_site"
	}
	find := func(match func(resource) bool) (resource, bool) {
		i := slices.IndexFunc(sites, match)
		if i < 0 {
			return resource{}, false
		}
		return sites[i], true
	}
	if orgSite != nil {
		if r, ok := find(func(r resource) bool { return r.ID == *orgSite }); ok {
			return r, ""
		}
		return resource{}, "wrong_site"
	}
	if s.cfg.SiteURL != "" {
		if r, ok := find(func(r resource) bool { return strings.EqualFold(strings.TrimRight(r.URL, "/"), s.cfg.SiteURL) }); ok {
			return r, ""
		}
		return resource{}, "wrong_site"
	}
	if len(sites) > 1 {
		return resource{}, "multiple_sites"
	}
	return sites[0], ""
}

func grantedScopes(tok *oauth2.Token, site resource) []string {
	if s, ok := tok.Extra("scope").(string); ok && s != "" {
		return strings.Fields(s)
	}
	return site.Scopes
}

func (s *Service) accessibleResources(ctx context.Context, accessToken string) ([]resource, error) {
	var out []resource
	err := s.getJSON(ctx, s.cfg.APIURL+"/oauth/token/accessible-resources", accessToken, &out)
	return out, err
}

type atlassianUser struct {
	AccountID string `json:"account_id"`
	Name      string `json:"name"`
	Email     string `json:"email"`
}

func (s *Service) atlassianMe(ctx context.Context, accessToken string) (atlassianUser, error) {
	var u atlassianUser
	if err := s.getJSON(ctx, s.cfg.APIURL+"/me", accessToken, &u); err != nil {
		return u, err
	}
	if u.AccountID == "" {
		return u, errors.New("atlassian: /me sem account_id")
	}
	return u, nil
}

func (s *Service) getJSON(ctx context.Context, u, accessToken string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	res, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("atlassian: GET %s: %w", req.URL.Path, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		return fmt.Errorf("atlassian: GET %s respondeu %d: %s", req.URL.Path, res.StatusCode, b)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// fail volta para a SPA com ?jira_error=<código>, que a tela traduz.
func (s *Service) fail(w http.ResponseWriter, r *http.Request, returnTo, code string, err error) {
	level := slog.LevelWarn
	if code == "internal" {
		level = slog.LevelError
	}
	s.logger.Log(r.Context(), level, "conexão com o jira falhou", "code", code, "err", err)
	http.Redirect(w, r, withParam(returnTo, "jira_error", code), http.StatusSeeOther)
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

func isUniqueViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}
