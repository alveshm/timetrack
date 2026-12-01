-- name: CreateActivity :one
INSERT INTO activities (organization_id, name, billable)
VALUES (@organization_id, @name, @billable)
RETURNING *;

-- name: ListActiveActivities :many
SELECT * FROM activities
WHERE organization_id = @organization_id AND active
ORDER BY name;

-- name: ListActivities :many
-- Todas as atividades da organização, ativas ou não (tela de admin).
SELECT * FROM activities
WHERE organization_id = @organization_id
ORDER BY name;

-- name: GetActivity :one
SELECT * FROM activities
WHERE organization_id = @organization_id AND id = @id;

-- name: UpdateActivity :one
-- Só os campos não nulos mudam. Filtra pela organização da sessão.
UPDATE activities
SET name = coalesce(sqlc.narg('name'), name),
    billable = coalesce(sqlc.narg('billable'), billable),
    active = coalesce(sqlc.narg('active'), active)
WHERE organization_id = @organization_id AND id = @id
RETURNING *;
