package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/time/rate"
)

const (
	// maxAttempts é quantas vezes uma chamada tenta antes de desistir quando o
	// Jira responde 429 ou 503.
	maxAttempts = 4
	// maxRetryWait limita o Retry-After que aceitamos esperar.
	maxRetryWait = 30 * time.Second
)

// Client chama a API REST do Jira Cloud em nome de uma pessoa, pelo gateway
// https://api.atlassian.com/ex/jira/{cloudId}.
//
// Cada pessoa tem um limite de chamadas por segundo (JIRA_RATE_LIMIT). Quando
// o Jira responde 429 ou 503, o cliente espera o Retry-After (ou um intervalo
// crescente) e tenta de novo. Um 401 renova o token uma vez e repete.
type Client struct {
	svc     *Service
	userID  uuid.UUID
	siteID  string
	siteURL string
	// accountID é a conta Atlassian da pessoa (para atribuir issues a ela).
	accountID string
	token     string
	limiter   *rate.Limiter
}

// Client devolve um cliente do Jira para a pessoa, com token válido.
// Erros: ErrNotConfigured, ErrNotConnected, ErrNeedsReauth.
func (s *Service) Client(ctx context.Context, userID uuid.UUID) (*Client, error) {
	if !s.cfg.Enabled {
		return nil, ErrNotConfigured
	}
	c, tok, err := s.connectionToken(ctx, userID, false)
	if err != nil {
		return nil, err
	}
	return &Client{
		svc:       s,
		userID:    userID,
		siteID:    c.SiteID,
		siteURL:   c.SiteUrl,
		accountID: c.ExternalAccountID,
		token:     tok,
		limiter:   s.limiter(userID),
	}, nil
}

// SiteURL é o endereço do site Jira (para montar links de issues).
func (c *Client) SiteURL() string { return c.siteURL }

// APIError é uma resposta de erro do Jira.
type APIError struct {
	StatusCode int
	Method     string
	Path       string
	// Messages junta errorMessages e errors do corpo, quando vierem.
	Messages []string
}

func (e *APIError) Error() string {
	msg := fmt.Sprintf("jira: %s %s respondeu %d", e.Method, e.Path, e.StatusCode)
	if len(e.Messages) > 0 {
		msg += ": " + strings.Join(e.Messages, "; ")
	}
	return msg
}

// IsNotFound diz se o erro é um 404 do Jira (issue apagada ou sem permissão).
func IsNotFound(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.StatusCode == http.StatusNotFound
}

// Do chama path (por exemplo "/rest/api/3/myself") no site da pessoa. body,
// se não for nil, vai como JSON; out, se não for nil, recebe o JSON da resposta.
func (c *Client) Do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
	}
	u := c.svc.cfg.APIURL + "/ex/jira/" + url.PathEscape(c.siteID) + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}

	refreshed := false
	for attempt := 1; ; attempt++ {
		if err := c.limiter.Wait(ctx); err != nil {
			return err
		}
		res, err := c.send(ctx, method, u, payload)
		if err != nil {
			return err
		}
		switch {
		case res.StatusCode == http.StatusUnauthorized && !refreshed:
			// O token pode ter sido revogado antes de vencer: renova uma vez.
			drain(res)
			refreshed = true
			_, tok, err := c.svc.connectionToken(ctx, c.userID, true)
			if err != nil {
				return err
			}
			c.token = tok
			continue
		case (res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusServiceUnavailable) && attempt < maxAttempts:
			wait := retryAfter(res, attempt)
			drain(res)
			c.svc.logger.WarnContext(ctx, "jira pediu para esperar", "status", res.StatusCode, "wait", wait, "attempt", attempt, "path", path)
			if err := c.svc.sleep(ctx, wait); err != nil {
				return err
			}
			continue
		}
		return c.decode(res, method, path, out)
	}
}

func (c *Client) send(ctx context.Context, method, u string, payload []byte) (*http.Response, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.svc.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jira: %s %s: %w", method, req.URL.Path, err)
	}
	return res, nil
}

func (c *Client) decode(res *http.Response, method, path string, out any) error {
	defer res.Body.Close()
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		if out == nil || res.StatusCode == http.StatusNoContent {
			return nil
		}
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			return fmt.Errorf("jira: resposta inválida de %s %s: %w", method, path, err)
		}
		return nil
	}
	apiErr := &APIError{StatusCode: res.StatusCode, Method: method, Path: path}
	var body struct {
		ErrorMessages []string          `json:"errorMessages"`
		Errors        map[string]string `json:"errors"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&body) == nil {
		apiErr.Messages = append(apiErr.Messages, body.ErrorMessages...)
		for k, v := range body.Errors {
			apiErr.Messages = append(apiErr.Messages, k+": "+v)
		}
	}
	if res.StatusCode == http.StatusUnauthorized {
		// Mesmo com token novo o Jira recusa: o acesso foi revogado.
		return errors.Join(ErrNeedsReauth, c.svc.markNeedsReauthByUser(context.WithoutCancel(res.Request.Context()), c.userID, apiErr.Error()), apiErr)
	}
	return apiErr
}

// retryAfter lê o Retry-After (em segundos) ou usa 1 s, 2 s, 4 s... com variação.
func retryAfter(res *http.Response, attempt int) time.Duration {
	if s := res.Header.Get("Retry-After"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n >= 0 {
			return min(time.Duration(n)*time.Second, maxRetryWait)
		}
	}
	base := time.Second << (attempt - 1)
	return base + rand.N(base/2+1)
}

func drain(res *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	res.Body.Close()
}

// User é a conta da pessoa no Jira (GET /rest/api/3/myself).
type User struct {
	AccountID    string `json:"accountId"`
	DisplayName  string `json:"displayName"`
	EmailAddress string `json:"emailAddress"`
	TimeZone     string `json:"timeZone"`
	Active       bool   `json:"active"`
}

// Myself lê a conta da pessoa no Jira.
func (c *Client) Myself(ctx context.Context) (User, error) {
	var u User
	err := c.Do(ctx, http.MethodGet, "/rest/api/3/myself", nil, nil, &u)
	return u, err
}
