package outlook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// graphAttempts é quantas vezes uma chamada tenta quando o Graph responde
	// 429, 503 ou 504 (limite de taxa ou instabilidade).
	graphAttempts = 4
	// maxRetryWait limita o Retry-After que aceitamos esperar.
	maxRetryWait = 30 * time.Second
)

// graphClient chama o Microsoft Graph em nome de uma pessoa.
type graphClient struct {
	svc    *Service
	userID uuid.UUID
	token  string
	// noRefresh: o token ainda não está gravado (callback da conexão), então
	// um 401 não tem o que renovar.
	noRefresh bool
}

// client devolve um cliente do Graph para a pessoa, com token válido.
func (s *Service) client(ctx context.Context, userID uuid.UUID) (*graphClient, error) {
	if !s.cfg.Enabled {
		return nil, ErrNotConfigured
	}
	_, tok, err := s.connectionToken(ctx, userID, false)
	if err != nil {
		return nil, err
	}
	return &graphClient{svc: s, userID: userID, token: tok}, nil
}

// GraphError é uma resposta de erro do Graph.
type GraphError struct {
	StatusCode int
	Method     string
	Path       string
	Code       string
	Message    string
}

func (e *GraphError) Error() string {
	msg := fmt.Sprintf("graph: %s %s respondeu %d", e.Method, e.Path, e.StatusCode)
	if e.Code != "" {
		msg += " " + e.Code
	}
	if e.Message != "" {
		msg += ": " + e.Message
	}
	return msg
}

func isStatus(err error, status int) bool {
	var e *GraphError
	return errors.As(err, &e) && e.StatusCode == status
}

// do chama o Graph. target é um caminho ("/me") ou um link completo devolvido
// pelo próprio Graph (@odata.nextLink, @odata.deltaLink). body, se não for
// nil, vai como JSON; out recebe o JSON da resposta.
func (c *graphClient) do(ctx context.Context, method, target string, body, out any, headers ...string) error {
	u := target
	if strings.HasPrefix(target, "/") {
		u = c.svc.cfg.GraphURL + target
	} else if !strings.HasPrefix(target, c.svc.cfg.GraphURL+"/") {
		// Só seguimos links do próprio Graph: o token não sai para outro host.
		return fmt.Errorf("graph: link fora do Graph: %q", target)
	}
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
	}

	refreshed := false
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		res, err := c.svc.http.Do(req)
		if err != nil {
			return fmt.Errorf("graph: %s %s: %w", method, req.URL.Path, err)
		}
		switch {
		case res.StatusCode == http.StatusUnauthorized && !refreshed && !c.noRefresh:
			drain(res)
			refreshed = true
			_, tok, err := c.svc.connectionToken(ctx, c.userID, true)
			if err != nil {
				return err
			}
			c.token = tok
			continue
		case (res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusServiceUnavailable ||
			res.StatusCode == http.StatusGatewayTimeout) && attempt < graphAttempts:
			wait := retryAfter(res.Header.Get("Retry-After"), attempt)
			drain(res)
			if err := sleepCtx(ctx, wait); err != nil {
				return err
			}
			continue
		}
		defer res.Body.Close()
		if res.StatusCode >= 300 {
			return graphError(res, method, req.URL.Path)
		}
		if out == nil || res.StatusCode == http.StatusNoContent {
			return nil
		}
		return json.NewDecoder(res.Body).Decode(out)
	}
}

func graphError(res *http.Response, method, path string) error {
	e := &GraphError{StatusCode: res.StatusCode, Method: method, Path: path}
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	if json.Unmarshal(raw, &body) == nil {
		e.Code, e.Message = body.Error.Code, body.Error.Message
	}
	return e
}

func retryAfter(h string, attempt int) time.Duration {
	if secs, err := strconv.Atoi(strings.TrimSpace(h)); err == nil && secs >= 0 {
		return min(time.Duration(secs)*time.Second, maxRetryWait)
	}
	return min(time.Duration(attempt*attempt)*500*time.Millisecond, maxRetryWait)
}

func drain(res *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	res.Body.Close()
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
