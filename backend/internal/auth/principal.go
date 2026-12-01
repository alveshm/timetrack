// Package auth faz o login (e-mail e senha, com cadastro pela tela, e conta
// Microsoft por OIDC no Entra ID), cria a pessoa no primeiro acesso e mantém
// as sessões em cookie.
//
// O navegador nunca recebe tokens (padrão BFF): a API confere a senha ou o ID
// token da Microsoft e devolve só um cookie de sessão opaco. Cada
// requisição autenticada carrega um Principal no contexto; os handlers e as
// queries usam o UserID e o OrganizationID dele para filtrar os dados.
package auth

import (
	"context"

	"github.com/google/uuid"
)

// Papéis de uma pessoa, iguais ao CHECK da coluna users.role.
const (
	RoleMember  = "member"
	RoleManager = "manager"
	RoleAdmin   = "admin"
)

// Principal é quem fez a requisição.
type Principal struct {
	UserID         uuid.UUID
	OrganizationID uuid.UUID
	Role           string
	SessionID      uuid.UUID
	// CSRFToken é o valor que a requisição precisa mandar em X-CSRF-Token
	// para alterar dados.
	CSRFToken string
}

// IsAdmin diz se a pessoa administra a organização.
func (p Principal) IsAdmin() bool { return p.Role == RoleAdmin }

// IsManager diz se a pessoa é gestora (ou admin, que pode tudo o que gestor pode).
func (p Principal) IsManager() bool { return p.Role == RoleManager || p.Role == RoleAdmin }

type principalKey struct{}

// WithPrincipal devolve um contexto com a pessoa da requisição.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// FromContext devolve a pessoa da requisição. ok é false em rotas públicas
// sem sessão; nas rotas protegidas o middleware já respondeu 401 antes.
func FromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}
