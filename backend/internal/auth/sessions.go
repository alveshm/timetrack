package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alveshm/timetrack/backend/internal/db"
)

// touchEvery é de quanto em quanto tempo uma sessão em uso renova a validade.
// Evita um UPDATE por requisição.
const touchEvery = time.Minute

// ErrNoSession indica cookie ausente, inválido, expirado ou de pessoa desativada.
var ErrNoSession = errors.New("sessão inválida")

// cookieName é o nome do cookie de sessão. Em HTTPS ganha o prefixo __Host-,
// que obriga Secure, Path=/ e nenhum Domain (o cookie não vaza para subdomínios).
func (a *Auth) cookieName() string {
	if a.cfg.CookieSecure {
		return "__Host-timetrack_session"
	}
	return "timetrack_session"
}

// newSession cria a sessão no banco e devolve o token que vai no cookie.
func (a *Auth) newSession(ctx context.Context, userID uuid.UUID, userAgent string) (string, db.Session, error) {
	token := randomToken()
	now := a.now()
	s, err := a.q.CreateSession(ctx, db.CreateSessionParams{
		TokenHash: hashToken(token),
		UserID:    userID,
		CsrfToken: randomToken(),
		UserAgent: truncate(userAgent, 512),
		ExpiresAt: a.expiry(now, now),
	})
	if err != nil {
		return "", db.Session{}, fmt.Errorf("criar sessão: %w", err)
	}
	return token, s, nil
}

// expiry é o fim da sessão: o menor entre o limite de inatividade e a duração máxima.
func (a *Auth) expiry(createdAt, now time.Time) time.Time {
	idle := now.Add(a.cfg.SessionIdleTimeout)
	if limit := createdAt.Add(a.cfg.SessionMaxAge); limit.Before(idle) {
		return limit
	}
	return idle
}

// lookup acha a sessão do token e renova a validade dela.
func (a *Auth) lookup(ctx context.Context, token string) (Principal, error) {
	if token == "" {
		return Principal{}, ErrNoSession
	}
	row, err := a.q.GetSessionByTokenHash(ctx, hashToken(token))
	if errors.Is(err, pgx.ErrNoRows) {
		return Principal{}, ErrNoSession
	}
	if err != nil {
		return Principal{}, fmt.Errorf("ler sessão: %w", err)
	}
	now := a.now()
	if now.Sub(row.LastSeenAt) > touchEvery {
		err := a.q.TouchSession(ctx, db.TouchSessionParams{ID: row.SessionID, ExpiresAt: a.expiry(row.SessionCreatedAt, now)})
		if err != nil {
			return Principal{}, fmt.Errorf("renovar sessão: %w", err)
		}
	}
	return Principal{
		UserID:         row.UserID,
		OrganizationID: row.OrganizationID,
		Role:           row.Role,
		SessionID:      row.SessionID,
		CSRFToken:      row.CsrfToken,
	}, nil
}

func (a *Auth) principalFromRequest(r *http.Request) (Principal, error) {
	c, err := r.Cookie(a.cookieName())
	if err != nil {
		return Principal{}, ErrNoSession
	}
	return a.lookup(r.Context(), c.Value)
}

func (a *Auth) setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     a.cookieName(),
		Value:    token,
		Path:     "/",
		MaxAge:   int(a.cfg.SessionMaxAge.Seconds()),
		HttpOnly: true,
		Secure:   a.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *Auth) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     a.cookieName(),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   a.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

// randomToken devolve 32 bytes aleatórios em base64url.
func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("auth: sem fonte de aleatoriedade: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
