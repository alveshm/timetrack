package api

import (
	"context"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
)

// Pessoas da organização (M07). Só admin lê e altera. As pessoas são criadas
// só pelo próprio cadastro (internal/auth); aqui o admin muda papel e fuso e
// desativa quem saiu.

const userNameMax = 200

func toUser(u db.User) User {
	return User{
		Id:       u.ID,
		Email:    u.Email,
		Name:     u.Name,
		Role:     Role(u.Role),
		Timezone: u.Timezone,
		Active:   u.Active,
	}
}

// ListUsers devolve as pessoas da organização do admin.
func (s *Server) ListUsers(ctx context.Context, _ ListUsersRequestObject) (ListUsersResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return ListUsers401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
	}
	if !p.IsAdmin() {
		return ListUsers403JSONResponse{ForbiddenJSONResponse(errForbiddenAdmin)}, nil
	}
	q, err := s.queries()
	if err != nil {
		return nil, err
	}
	rows, err := q.ListUsers(ctx, p.OrganizationID)
	if err != nil {
		return nil, err
	}
	items := make([]User, len(rows))
	for i, u := range rows {
		items[i] = toUser(u)
	}
	return ListUsers200JSONResponse{Items: items}, nil
}

// UpdateUser muda nome, papel, fuso ou situação de uma pessoa. Desativar
// encerra as sessões dela na mesma transação.
func (s *Server) UpdateUser(ctx context.Context, req UpdateUserRequestObject) (UpdateUserResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return UpdateUser401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
	}
	if !p.IsAdmin() {
		return UpdateUser403JSONResponse{ForbiddenJSONResponse(errForbiddenAdmin)}, nil
	}
	bad := func(code, msg string) (UpdateUserResponseObject, error) {
		return UpdateUser400JSONResponse{BadRequestJSONResponse(apiError(code, msg))}, nil
	}
	if req.Body == nil {
		return bad("bad_request", "corpo vazio")
	}
	b := req.Body
	params := db.UpdateUserByAdminParams{OrganizationID: p.OrganizationID, ID: req.UserId, Active: b.Active}
	if b.Name != nil {
		name, ok := cleanName(*b.Name, userNameMax)
		if !ok {
			return bad("invalid_name", "o nome precisa ter de 1 a 200 caracteres")
		}
		params.Name = &name
	}
	if b.Role != nil {
		if !validRole(*b.Role) {
			return bad("invalid_role", "papel inválido")
		}
		r := string(*b.Role)
		params.Role = &r
	}
	if b.Timezone != nil {
		if !validTimezone(*b.Timezone) {
			return bad("invalid_timezone", "fuso inválido (use um nome IANA, como America/Sao_Paulo)")
		}
		params.Timezone = b.Timezone
	}
	// O admin não se tranca para fora: sem isso a organização pode ficar sem admin.
	if req.UserId == p.UserID && ((b.Role != nil && *b.Role != Admin) || (b.Active != nil && !*b.Active)) {
		return UpdateUser409JSONResponse{ConflictJSONResponse(apiError("self_lockout", "você não pode tirar o próprio papel de admin nem se desativar"))}, nil
	}

	var u db.User
	err := s.inTx(ctx, func(q *db.Queries) error {
		before, err := q.GetUserInOrganization(ctx, db.GetUserInOrganizationParams{OrganizationID: p.OrganizationID, ID: req.UserId})
		if err != nil {
			return err
		}
		u, err = q.UpdateUserByAdmin(ctx, params)
		if err != nil {
			return err
		}
		if before.Active && !u.Active {
			if err := q.DeleteUserSessions(ctx, u.ID); err != nil {
				return err
			}
		}
		return audit(ctx, q, p, "user", u.ID, "update", map[string]any{"before": toUser(before), "after": toUser(u)})
	})
	switch {
	case isNotFound(err):
		return UpdateUser404JSONResponse{NotFoundJSONResponse(apiError("not_found", "pessoa não encontrada"))}, nil
	case err != nil:
		return nil, err
	}
	return UpdateUser200JSONResponse(toUser(u)), nil
}
