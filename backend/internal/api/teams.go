package api

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
)

// Equipes (M07). Só admin monta as equipes; os gestores de cada uma (is_manager)
// aprovam as horas dos membros na aprovação semanal (M15).

const teamNameMax = 120

var errTeamNotFound = apiError("not_found", "equipe não encontrada")

// teamsWithMembers junta equipes e membros. members vem de ListTeamMembers.
func teamsWithMembers(teams []db.Team, members []db.ListTeamMembersRow) []Team {
	byTeam := make(map[uuid.UUID][]TeamMember, len(teams))
	for _, m := range members {
		byTeam[m.TeamID] = append(byTeam[m.TeamID], TeamMember{
			UserId: m.UserID, Name: m.Name, Email: m.Email, IsManager: m.IsManager,
		})
	}
	out := make([]Team, len(teams))
	for i, t := range teams {
		ms := byTeam[t.ID]
		if ms == nil {
			ms = []TeamMember{}
		}
		out[i] = Team{Id: t.ID, Name: t.Name, Members: ms}
	}
	return out
}

// loadTeam lê uma equipe da organização com os membros.
func loadTeam(ctx context.Context, q *db.Queries, orgID, teamID uuid.UUID) (Team, error) {
	t, err := q.GetTeam(ctx, db.GetTeamParams{OrganizationID: orgID, ID: teamID})
	if err != nil {
		return Team{}, err
	}
	members, err := q.ListTeamMembers(ctx, orgID)
	if err != nil {
		return Team{}, err
	}
	return teamsWithMembers([]db.Team{t}, members)[0], nil
}

// ListTeams devolve as equipes da organização com os membros.
func (s *Server) ListTeams(ctx context.Context, _ ListTeamsRequestObject) (ListTeamsResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return ListTeams401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
	}
	if !p.IsAdmin() {
		return ListTeams403JSONResponse{ForbiddenJSONResponse(errForbiddenAdmin)}, nil
	}
	q, err := s.queries()
	if err != nil {
		return nil, err
	}
	teams, err := q.ListTeams(ctx, p.OrganizationID)
	if err != nil {
		return nil, err
	}
	members, err := q.ListTeamMembers(ctx, p.OrganizationID)
	if err != nil {
		return nil, err
	}
	return ListTeams200JSONResponse{Items: teamsWithMembers(teams, members)}, nil
}

// CreateTeam cria uma equipe vazia.
func (s *Server) CreateTeam(ctx context.Context, req CreateTeamRequestObject) (CreateTeamResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return CreateTeam401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
	}
	if !p.IsAdmin() {
		return CreateTeam403JSONResponse{ForbiddenJSONResponse(errForbiddenAdmin)}, nil
	}
	if req.Body == nil {
		return CreateTeam400JSONResponse{BadRequestJSONResponse(apiError("bad_request", "corpo vazio"))}, nil
	}
	name, ok := cleanName(req.Body.Name, teamNameMax)
	if !ok {
		return CreateTeam400JSONResponse{BadRequestJSONResponse(apiError("invalid_name", "o nome precisa ter de 1 a 120 caracteres"))}, nil
	}
	var t db.Team
	err := s.inTx(ctx, func(q *db.Queries) error {
		var err error
		t, err = q.CreateTeam(ctx, db.CreateTeamParams{OrganizationID: p.OrganizationID, Name: name})
		if err != nil {
			return err
		}
		return audit(ctx, q, p, "team", t.ID, "create", map[string]any{"name": name})
	})
	if isUniqueViolation(err) {
		return CreateTeam409JSONResponse{ConflictJSONResponse(apiError("name_taken", "já existe uma equipe com esse nome"))}, nil
	}
	if err != nil {
		return nil, err
	}
	return CreateTeam201JSONResponse{Id: t.ID, Name: t.Name, Members: []TeamMember{}}, nil
}

// UpdateTeam renomeia uma equipe.
func (s *Server) UpdateTeam(ctx context.Context, req UpdateTeamRequestObject) (UpdateTeamResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return UpdateTeam401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
	}
	if !p.IsAdmin() {
		return UpdateTeam403JSONResponse{ForbiddenJSONResponse(errForbiddenAdmin)}, nil
	}
	if req.Body == nil {
		return UpdateTeam400JSONResponse{BadRequestJSONResponse(apiError("bad_request", "corpo vazio"))}, nil
	}
	name, ok := cleanName(req.Body.Name, teamNameMax)
	if !ok {
		return UpdateTeam400JSONResponse{BadRequestJSONResponse(apiError("invalid_name", "o nome precisa ter de 1 a 120 caracteres"))}, nil
	}
	var team Team
	err := s.inTx(ctx, func(q *db.Queries) error {
		before, err := q.GetTeam(ctx, db.GetTeamParams{OrganizationID: p.OrganizationID, ID: req.TeamId})
		if err != nil {
			return err
		}
		if _, err := q.RenameTeam(ctx, db.RenameTeamParams{OrganizationID: p.OrganizationID, ID: req.TeamId, Name: name}); err != nil {
			return err
		}
		if err := audit(ctx, q, p, "team", req.TeamId, "update", map[string]any{"before": before.Name, "after": name}); err != nil {
			return err
		}
		team, err = loadTeam(ctx, q, p.OrganizationID, req.TeamId)
		return err
	})
	switch {
	case isNotFound(err):
		return UpdateTeam404JSONResponse{NotFoundJSONResponse(errTeamNotFound)}, nil
	case isUniqueViolation(err):
		return UpdateTeam409JSONResponse{ConflictJSONResponse(apiError("name_taken", "já existe uma equipe com esse nome"))}, nil
	case err != nil:
		return nil, err
	}
	return UpdateTeam200JSONResponse(team), nil
}

// DeleteTeam apaga a equipe e os vínculos (as pessoas ficam).
func (s *Server) DeleteTeam(ctx context.Context, req DeleteTeamRequestObject) (DeleteTeamResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return DeleteTeam401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
	}
	if !p.IsAdmin() {
		return DeleteTeam403JSONResponse{ForbiddenJSONResponse(errForbiddenAdmin)}, nil
	}
	err := s.inTx(ctx, func(q *db.Queries) error {
		before, err := loadTeam(ctx, q, p.OrganizationID, req.TeamId)
		if err != nil {
			return err
		}
		if _, err := q.DeleteTeam(ctx, db.DeleteTeamParams{OrganizationID: p.OrganizationID, ID: req.TeamId}); err != nil {
			return err
		}
		return audit(ctx, q, p, "team", req.TeamId, "delete", before)
	})
	switch {
	case isNotFound(err):
		return DeleteTeam404JSONResponse{NotFoundJSONResponse(errTeamNotFound)}, nil
	case err != nil:
		return nil, err
	}
	return DeleteTeam204Response{}, nil
}

// PutTeamMember põe a pessoa na equipe ou muda se ela é gestora.
func (s *Server) PutTeamMember(ctx context.Context, req PutTeamMemberRequestObject) (PutTeamMemberResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return PutTeamMember401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
	}
	if !p.IsAdmin() {
		return PutTeamMember403JSONResponse{ForbiddenJSONResponse(errForbiddenAdmin)}, nil
	}
	isManager := req.Body != nil && req.Body.IsManager
	var team Team
	err := s.inTx(ctx, func(q *db.Queries) error {
		n, err := q.UpsertTeamMember(ctx, db.UpsertTeamMemberParams{
			OrganizationID: p.OrganizationID, TeamID: req.TeamId, UserID: req.UserId, IsManager: isManager,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return errMemberNotFound
		}
		if err := audit(ctx, q, p, "team", req.TeamId, "put_member", map[string]any{"userId": req.UserId, "isManager": isManager}); err != nil {
			return err
		}
		team, err = loadTeam(ctx, q, p.OrganizationID, req.TeamId)
		return err
	})
	switch {
	case errors.Is(err, errMemberNotFound):
		return PutTeamMember404JSONResponse{NotFoundJSONResponse(apiError("not_found", "equipe ou pessoa não encontrada"))}, nil
	case err != nil:
		return nil, err
	}
	return PutTeamMember200JSONResponse(team), nil
}

// DeleteTeamMember tira a pessoa da equipe.
func (s *Server) DeleteTeamMember(ctx context.Context, req DeleteTeamMemberRequestObject) (DeleteTeamMemberResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return DeleteTeamMember401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
	}
	if !p.IsAdmin() {
		return DeleteTeamMember403JSONResponse{ForbiddenJSONResponse(errForbiddenAdmin)}, nil
	}
	var team Team
	err := s.inTx(ctx, func(q *db.Queries) error {
		n, err := q.DeleteTeamMember(ctx, db.DeleteTeamMemberParams{
			OrganizationID: p.OrganizationID, TeamID: req.TeamId, UserID: req.UserId,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return errMemberNotFound
		}
		if err := audit(ctx, q, p, "team", req.TeamId, "remove_member", map[string]any{"userId": req.UserId}); err != nil {
			return err
		}
		team, err = loadTeam(ctx, q, p.OrganizationID, req.TeamId)
		return err
	})
	switch {
	case errors.Is(err, errMemberNotFound):
		return DeleteTeamMember404JSONResponse{NotFoundJSONResponse(apiError("not_found", "a pessoa não está nessa equipe"))}, nil
	case err != nil:
		return nil, err
	}
	return DeleteTeamMember200JSONResponse(team), nil
}
