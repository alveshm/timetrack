-- name: CreateOrganization :one
INSERT INTO organizations (name, default_timezone)
VALUES (@name, @default_timezone)
RETURNING *;

-- name: GetOrganization :one
SELECT * FROM organizations WHERE id = @id;
