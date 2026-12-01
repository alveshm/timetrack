package jira

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"

	"github.com/alveshm/timetrack/backend/internal/db"
)

// refreshMargin renova o access token um pouco antes de vencer, para ele não
// expirar no meio de uma chamada. O da Atlassian vale 1 hora.
const refreshMargin = 2 * time.Minute

func tokenAAD(userID uuid.UUID, kind string) []byte {
	return []byte(Provider + ":" + userID.String() + ":" + kind)
}

func (s *Service) seal(userID uuid.UUID, kind, value string) ([]byte, error) {
	if value == "" {
		return nil, nil
	}
	return s.box.Seal([]byte(value), tokenAAD(userID, kind))
}

func (s *Service) open(userID uuid.UUID, kind string, sealed []byte) (string, error) {
	if len(sealed) == 0 {
		return "", nil
	}
	b, err := s.box.Open(sealed, tokenAAD(userID, kind))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// connectionToken devolve a conexão e um access token válido, renovando se
// preciso. force renova mesmo se o token atual ainda não venceu (o Jira
// respondeu 401 com ele).
func (s *Service) connectionToken(ctx context.Context, userID uuid.UUID, force bool) (db.IntegrationConnection, string, error) {
	c, err := s.q.GetIntegrationConnection(ctx, db.GetIntegrationConnectionParams{UserID: userID, Provider: Provider})
	if errors.Is(err, pgx.ErrNoRows) {
		return c, "", ErrNotConnected
	}
	if err != nil {
		return c, "", err
	}
	if c.Status == "needs_reauth" {
		return c, "", ErrNeedsReauth
	}
	if !force && c.AccessExpiresAt.After(s.now().Add(refreshMargin)) {
		tok, err := s.open(userID, "access", c.AccessTokenEnc)
		if err != nil {
			return c, "", fmt.Errorf("decifrar o token do Jira: %w", err)
		}
		return c, tok, nil
	}
	return s.refresh(ctx, userID, c.AccessTokenEnc)
}

// refresh renova o token com a linha travada. A Atlassian gira o refresh token
// (o antigo para de valer quando o novo sai), então duas renovações ao mesmo
// tempo derrubariam a conexão; a trava faz a segunda reaproveitar o token que a
// primeira gravou. staleAccess é o token que o chamador viu: se a linha já tem
// outro, alguém renovou antes.
func (s *Service) refresh(ctx context.Context, userID uuid.UUID, staleAccess []byte) (db.IntegrationConnection, string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return db.IntegrationConnection{}, "", err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // depois do Commit não faz nada
	q := s.q.WithTx(tx)

	c, err := q.LockIntegrationConnection(ctx, db.LockIntegrationConnectionParams{UserID: userID, Provider: Provider})
	if errors.Is(err, pgx.ErrNoRows) {
		return c, "", ErrNotConnected
	}
	if err != nil {
		return c, "", err
	}
	if c.Status == "needs_reauth" {
		return c, "", ErrNeedsReauth
	}
	if string(c.AccessTokenEnc) != string(staleAccess) && c.AccessExpiresAt.After(s.now().Add(refreshMargin)) {
		tok, err := s.open(userID, "access", c.AccessTokenEnc)
		return c, tok, err
	}

	refreshToken, err := s.open(userID, "refresh", c.RefreshTokenEnc)
	if err != nil {
		return c, "", fmt.Errorf("decifrar o refresh token do Jira: %w", err)
	}
	if refreshToken == "" {
		return c, "", s.markNeedsReauth(ctx, tx, q, c, "sem refresh token")
	}

	octx := context.WithValue(ctx, oauth2.HTTPClient, s.http)
	tok, err := s.oauth.TokenSource(octx, &oauth2.Token{RefreshToken: refreshToken}).Token()
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) && (re.ErrorCode == "invalid_grant" || re.ErrorCode == "unauthorized_client" || (re.Response != nil && (re.Response.StatusCode == 401 || re.Response.StatusCode == 403))) {
			msg := re.ErrorCode
			if re.ErrorDescription != "" {
				msg += ": " + re.ErrorDescription
			}
			return c, "", s.markNeedsReauth(ctx, tx, q, c, "a Atlassian recusou a renovação ("+msg+")")
		}
		return c, "", fmt.Errorf("renovar o token do Jira: %w", err)
	}

	accessEnc, err := s.seal(userID, "access", tok.AccessToken)
	if err != nil {
		return c, "", err
	}
	newRefresh := tok.RefreshToken
	if newRefresh == "" {
		newRefresh = refreshToken
	}
	refreshEnc, err := s.seal(userID, "refresh", newRefresh)
	if err != nil {
		return c, "", err
	}
	expires := expiryOf(tok, s.now())
	if err := q.UpdateIntegrationTokens(ctx, db.UpdateIntegrationTokensParams{
		ID:              c.ID,
		AccessTokenEnc:  accessEnc,
		RefreshTokenEnc: refreshEnc,
		AccessExpiresAt: expires,
	}); err != nil {
		return c, "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return c, "", err
	}
	c.AccessTokenEnc, c.RefreshTokenEnc, c.AccessExpiresAt = accessEnc, refreshEnc, expires
	s.logger.DebugContext(ctx, "token do jira renovado", "user_id", userID)
	return c, tok.AccessToken, nil
}

func (s *Service) markNeedsReauth(ctx context.Context, tx pgx.Tx, q *db.Queries, c db.IntegrationConnection, reason string) error {
	if err := q.MarkIntegrationNeedsReauth(ctx, db.MarkIntegrationNeedsReauthParams{ID: c.ID, LastError: reason}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	s.logger.WarnContext(ctx, "jira precisa ser reconectado", "user_id", c.UserID, "reason", reason)
	return ErrNeedsReauth
}

// expiryOf devolve quando o access token vence. Sem expires_in, assume 1 hora
// (o padrão da Atlassian).
func expiryOf(tok *oauth2.Token, now time.Time) time.Time {
	if tok.Expiry.IsZero() {
		return now.Add(time.Hour)
	}
	return tok.Expiry
}

// markNeedsReauthByUser marca a conexão da pessoa como needs_reauth fora de
// uma transação (o Jira recusou um token recém-renovado).
func (s *Service) markNeedsReauthByUser(ctx context.Context, userID uuid.UUID, reason string) error {
	c, err := s.q.GetIntegrationConnection(ctx, db.GetIntegrationConnectionParams{UserID: userID, Provider: Provider})
	if err != nil {
		return nil //nolint:nilerr // desconectada no meio do caminho: nada a marcar
	}
	s.logger.WarnContext(ctx, "jira precisa ser reconectado", "user_id", userID, "reason", reason)
	return s.q.MarkIntegrationNeedsReauth(ctx, db.MarkIntegrationNeedsReauthParams{ID: c.ID, LastError: reason})
}
