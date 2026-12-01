-- name: CreateTimeEntry :one
INSERT INTO time_entries (
    organization_id, user_id, jira_issue_id, activity_id,
    started_at, ended_at, description, source, calendar_event_id
) VALUES (
    @organization_id, @user_id, sqlc.narg('jira_issue_id'), sqlc.narg('activity_id'),
    @started_at, sqlc.narg('ended_at'), @description, @source, sqlc.narg('calendar_event_id')
)
RETURNING *;

-- name: GetTimeEntry :one
-- Sempre filtra pela pessoa: ninguém lê o lançamento de outra por esta query.
SELECT * FROM time_entries
WHERE id = @id AND user_id = @user_id AND deleted_at IS NULL;

-- name: ListTimeEntriesInRange :many
-- Lançamentos da pessoa que tocam o intervalo [from, to). Um timer aberto conta
-- como se terminasse agora.
SELECT * FROM time_entries
WHERE user_id = @user_id
  AND deleted_at IS NULL
  AND started_at < @range_end::timestamptz
  AND coalesce(ended_at, now()) > @range_start::timestamptz
ORDER BY started_at;

-- name: GetOpenTimer :one
SELECT * FROM time_entries
WHERE user_id = @user_id AND ended_at IS NULL AND deleted_at IS NULL;

-- name: StopTimer :one
UPDATE time_entries SET ended_at = @ended_at::timestamptz
WHERE id = @id AND user_id = @user_id AND ended_at IS NULL AND deleted_at IS NULL
RETURNING *;

-- name: SoftDeleteTimeEntry :execrows
UPDATE time_entries SET deleted_at = now()
WHERE id = @id AND user_id = @user_id AND deleted_at IS NULL;
