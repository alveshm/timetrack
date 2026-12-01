package api

import (
	"context"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
)

// Atividades internas (M07): trabalho sem issue no Jira, como reunião interna
// ou treinamento. Todos leem as ativas; só admin cadastra e altera.

const activityNameMax = 120

func toActivity(a db.Activity) Activity {
	return Activity{Id: a.ID, Name: a.Name, Billable: a.Billable, Active: a.Active}
}

// ListActivities devolve as atividades da organização da sessão.
func (s *Server) ListActivities(ctx context.Context, req ListActivitiesRequestObject) (ListActivitiesResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return ListActivities401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
	}
	all := req.Params.IncludeInactive != nil && *req.Params.IncludeInactive
	if all && !p.IsAdmin() {
		return ListActivities403JSONResponse{ForbiddenJSONResponse(apiError("forbidden", "só um admin vê atividades desativadas"))}, nil
	}
	q, err := s.queries()
	if err != nil {
		return nil, err
	}
	var rows []db.Activity
	if all {
		rows, err = q.ListActivities(ctx, p.OrganizationID)
	} else {
		rows, err = q.ListActiveActivities(ctx, p.OrganizationID)
	}
	if err != nil {
		return nil, err
	}
	items := make([]Activity, len(rows))
	for i, a := range rows {
		items[i] = toActivity(a)
	}
	return ListActivities200JSONResponse{Items: items}, nil
}

// CreateActivity cadastra uma atividade na organização do admin.
func (s *Server) CreateActivity(ctx context.Context, req CreateActivityRequestObject) (CreateActivityResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return CreateActivity401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
	}
	if !p.IsAdmin() {
		return CreateActivity403JSONResponse{ForbiddenJSONResponse(errForbiddenAdmin)}, nil
	}
	if req.Body == nil {
		return CreateActivity400JSONResponse{BadRequestJSONResponse(apiError("bad_request", "corpo vazio"))}, nil
	}
	name, ok := cleanName(req.Body.Name, activityNameMax)
	if !ok {
		return CreateActivity400JSONResponse{BadRequestJSONResponse(apiError("invalid_name", "o nome precisa ter de 1 a 120 caracteres"))}, nil
	}
	billable := req.Body.Billable != nil && *req.Body.Billable

	var a db.Activity
	err := s.inTx(ctx, func(q *db.Queries) error {
		var err error
		a, err = q.CreateActivity(ctx, db.CreateActivityParams{OrganizationID: p.OrganizationID, Name: name, Billable: billable})
		if err != nil {
			return err
		}
		return audit(ctx, q, p, "activity", a.ID, "create", map[string]any{"name": name, "billable": billable})
	})
	if isUniqueViolation(err) {
		return CreateActivity409JSONResponse{ConflictJSONResponse(apiError("name_taken", "já existe uma atividade com esse nome"))}, nil
	}
	if err != nil {
		return nil, err
	}
	return CreateActivity201JSONResponse(toActivity(a)), nil
}

// UpdateActivity altera nome, cobrança ou situação de uma atividade.
func (s *Server) UpdateActivity(ctx context.Context, req UpdateActivityRequestObject) (UpdateActivityResponseObject, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return UpdateActivity401JSONResponse{UnauthenticatedJSONResponse(errNoSessionBody)}, nil
	}
	if !p.IsAdmin() {
		return UpdateActivity403JSONResponse{ForbiddenJSONResponse(errForbiddenAdmin)}, nil
	}
	if req.Body == nil {
		return UpdateActivity400JSONResponse{BadRequestJSONResponse(apiError("bad_request", "corpo vazio"))}, nil
	}
	params := db.UpdateActivityParams{
		OrganizationID: p.OrganizationID,
		ID:             req.ActivityId,
		Billable:       req.Body.Billable,
		Active:         req.Body.Active,
	}
	if req.Body.Name != nil {
		name, ok := cleanName(*req.Body.Name, activityNameMax)
		if !ok {
			return UpdateActivity400JSONResponse{BadRequestJSONResponse(apiError("invalid_name", "o nome precisa ter de 1 a 120 caracteres"))}, nil
		}
		params.Name = &name
	}

	var a db.Activity
	err := s.inTx(ctx, func(q *db.Queries) error {
		before, err := q.GetActivity(ctx, db.GetActivityParams{OrganizationID: p.OrganizationID, ID: req.ActivityId})
		if err != nil {
			return err
		}
		a, err = q.UpdateActivity(ctx, params)
		if err != nil {
			return err
		}
		return audit(ctx, q, p, "activity", a.ID, "update", map[string]any{
			"before": toActivity(before), "after": toActivity(a),
		})
	})
	switch {
	case isNotFound(err):
		return UpdateActivity404JSONResponse{NotFoundJSONResponse(apiError("not_found", "atividade não encontrada"))}, nil
	case isUniqueViolation(err):
		return UpdateActivity409JSONResponse{ConflictJSONResponse(apiError("name_taken", "já existe uma atividade com esse nome"))}, nil
	case err != nil:
		return nil, err
	}
	return UpdateActivity200JSONResponse(toActivity(a)), nil
}
