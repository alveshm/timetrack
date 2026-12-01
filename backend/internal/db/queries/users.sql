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
