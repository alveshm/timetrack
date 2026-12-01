-- name: CreateUser :one
INSERT INTO users (organization_id, email, name, timezone, role, entra_object_id)
VALUES (@organization_id, @email, @name, @timezone, @role, sqlc.narg('entra_object_id'))
RETURNING *;

-- name: GetUser :one
SELECT * FROM users WHERE id = @id;

-- name: GetUserByEntraObjectID :one
SELECT * FROM users WHERE entra_object_id = @entra_object_id;

-- name: ListUsers :many
SELECT * FROM users
WHERE organization_id = @organization_id
ORDER BY name, id;

-- name: GetUserWithOrganization :one
SELECT
    u.id, u.email, u.name, u.timezone, u.role,
    o.id AS organization_id, o.name AS organization_name
FROM users u
JOIN organizations o ON o.id = u.organization_id
WHERE u.id = @id;

-- name: GetUserInOrganization :one
SELECT * FROM users
WHERE organization_id = @organization_id AND id = @id;

-- name: UpdateUserByAdmin :one
-- Só os campos não nulos mudam. Filtra pela organização da sessão.
UPDATE users
SET name = coalesce(sqlc.narg('name'), name),
    role = coalesce(sqlc.narg('role'), role),
    timezone = coalesce(sqlc.narg('timezone'), timezone),
    active = coalesce(sqlc.narg('active'), active)
WHERE organization_id = @organization_id AND id = @id
RETURNING *;
