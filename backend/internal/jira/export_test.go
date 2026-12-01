package jira

import (
	"context"
	"fmt"
	"time"

	"golang.org/x/oauth2"

	"github.com/alveshm/timetrack/backend/internal/auth"
)

// ConnectForTest grava a conexão da pessoa como se ela tivesse passado pelo
// consentimento da Atlassian, com os tokens dados.
func ConnectForTest(ctx context.Context, s *Service, p auth.Principal, siteID, siteURL, accountID, accessToken, refreshToken string) error {
	tok := &oauth2.Token{AccessToken: accessToken, RefreshToken: refreshToken, Expiry: time.Now().Add(time.Hour)}
	code, err := s.save(ctx, p, resource{ID: siteID, URL: siteURL, Name: "empresa", Scopes: []string{"read:jira-work", "write:jira-work", "read:jira-user"}}, atlassianUser{AccountID: accountID, Name: "Nome " + accountID}, tok)
	if err != nil {
		return fmt.Errorf("%s: %w", code, err)
	}
	return nil
}

var (
	KeyFromLink = keyFromLink
	TextJQL     = textJQL
)
