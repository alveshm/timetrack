package api

import (
	"context"
	"strings"

	"github.com/alveshm/timetrack/backend/internal/db"
)

// Pessoas da organização (M07). Só admin lê e altera. As pessoas também são
// criadas no primeiro login (internal/auth); aqui o admin pode cadastrar antes,
// definir papel e fuso, e desativar quem saiu.

const userNameMax = 200

func toUser(u db.User) User {
	return User{
		Id:       u.ID,
		Email:    u.Email,
		Name:     u.Name,
		Role:     Role(u.Role),
		Timezone: u.Timezone,
		Active:   u.Active,
		Linked:   u.EntraObjectID != nil,
	}
}

// ListUsers devolve as pessoas da organização do admin.
func (s *Server) ListUsers(ctx context.Context, _ ListUsersRequestObject) (ListUsersResponseObject, error) {
	p, ok := principal(ctx)
	if !ok {
		return ListUsers401JSONResponse{UnauthenticatedJSONResponse(errUnauthenticated)}, nil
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

// CreateUser cadastra uma pessoa que ainda não entrou. O login liga a conta
// Microsoft a ela pelo e-mail (auth.provisioner).
func (s *Server) CreateUser(ctx context.Context, req CreateUserRequestObject) (CreateUserResponseObject, error) {
	p, ok := principal(ctx)
	if !ok {
		return CreateUser401JSONResponse{UnauthenticatedJSONResponse(errUnauthenticated)}, nil
	}
	if !p.IsAdmin() {
		return CreateUser403JSONResponse{ForbiddenJSONResponse(errForbiddenAdmin)}, nil
	}
	bad := func(code, msg string) (CreateUserResponseObject, error) {
		return CreateUser400JSONResponse{BadRequestJSONResponse(apiError(code, msg))}, nil
	}
	if req.Body == nil {
		return bad("bad_request", "corpo vazio")
	}
	email := strings.TrimSpace(req.Body.Email)
	if at := strings.IndexByte(email, '@'); at < 1 || at == len(email)-1 || len(email) > 254 || strings.ContainsAny(email, " \t\r\n") {
		return bad("invalid_email", "e-mail inválido")
	}
	name, ok := cleanName(req.Body.Name, userNameMax)
	if !ok {
		return bad("invalid_name", "o nome precisa ter de 1 a 200 caracteres")
	}
	role := Member
	if req.Body.Role != nil {
		role = *req.Body.Role
	}
	if !validRole(role) {
		return bad("invalid_role", "papel inválido")
	}
	if req.Body.Timezone != nil && !validTimezone(*req.Body.Timezone) {
		return bad("invalid_timezone", "fuso inválido (use um nome IANA, como America/Sao_Paulo)")
	}

	var u db.User
	err := s.inTx(ctx, func(q *db.Queries) error {
		tz := ""
		if req.Body.Timezone != nil {
			tz = *req.Body.Timezone
		} else {
			org, err := q.GetOrganization(ctx, p.OrganizationID)
			if err != nil {
				return err
			}
			tz = org.DefaultTimezone
		}
		var err error
		u, err = q.CreateUser(ctx, db.CreateUserParams{
			OrganizationID: p.OrganizationID,
			Email:          email,
			Name:           name,
			Timezone:       tz,
			Role:           string(role),
		})
		if err != nil {
			return err
		}
		return audit(ctx, q, p, "user", u.ID, "create", toUser(u))
	})
	if isUniqueViolation(err) {
		return CreateUser409JSONResponse{ConflictJSONResponse(apiError("email_taken", "já existe uma pessoa com esse e-mail"))}, nil
	}
	if err != nil {
		return nil, err
	}
	return CreateUser201JSONResponse(toUser(u)), nil
}

// UpdateUser muda nome, papel, fuso ou situação de uma pessoa. Desativar
// encerra as sessões dela na mesma transação.
func (s *Server) UpdateUser(ctx context.Context, req UpdateUserRequestObject) (UpdateUserResponseObject, error) {
	p, ok := principal(ctx)
	if !ok {
		return UpdateUser401JSONResponse{UnauthenticatedJSONResponse(errUnauthenticated)}, nil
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
