-- name: CreateActivity :one
INSERT INTO activities (organization_id, name, billable)
VALUES (@organization_id, @name, @billable)
RETURNING *;

-- name: ListActiveActivities :many
SELECT * FROM activities
WHERE organization_id = @organization_id AND active
ORDER BY name;
