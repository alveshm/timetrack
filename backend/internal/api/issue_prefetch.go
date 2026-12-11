package api

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/jira"
)

// issueLookup é a parte da integração do Jira que busca uma issue pela chave
// com a conta da pessoa e grava a cópia local (jira.Service.LookupIssue).
type issueLookup interface {
	LookupIssue(ctx context.Context, p auth.Principal, key string) (jira.Issue, error)
}

// maxPrefetchedIssues limita quantas chaves um pedido busca no Jira (um lote
// de lançamentos pode trazer até 200 itens).
const maxPrefetchedIssues = 20

// prefetchIssues traz do Jira as issues que a pessoa informou pela chave e
// que ainda não estão na cópia local (por exemplo, uma chave digitada à mão
// em vez de escolhida no seletor). Roda antes da transação do lançamento:
// buscar no Jira lá dentro seguraria a conexão do banco durante a chamada.
//
// Erros não interrompem o pedido: sem Jira, sem conexão ou com a issue
// inexistente, a transação responde jira_issue_unknown como antes.
func (s *Server) prefetchIssues(ctx context.Context, p auth.Principal, keys ...*string) {
	lookup, ok := s.jira.(issueLookup)
	if !ok || s.entries == nil {
		return
	}
	q := db.New(s.entries.db)
	seen := make(map[string]bool)
	for _, k := range keys {
		if k == nil || seen[*k] {
			continue
		}
		seen[*k] = true
		if len(seen) > maxPrefetchedIssues {
			return
		}
		_, err := q.GetJiraIssueByKey(ctx, db.GetJiraIssueByKeyParams{OrganizationID: p.OrganizationID, Key: *k})
		if err == nil {
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return
		}
		_, _ = lookup.LookupIssue(ctx, p, *k)
	}
}
