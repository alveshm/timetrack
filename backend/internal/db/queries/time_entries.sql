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

-- name: ListTimeEntryViewsInRange :many
-- Igual a ListTimeEntriesInRange, já com a issue ou a atividade de cada bloco,
-- para o calendário não precisar de uma segunda chamada.
SELECT sqlc.embed(e),
       i.key        AS issue_key,
       i.summary    AS issue_summary,
       i.project_key AS issue_project_key,
       a.name       AS activity_name,
       l.sync_status    AS jira_sync_status,
       l.error_code     AS jira_sync_error_code,
       l.last_error     AS jira_sync_error,
       l.last_synced_at AS jira_synced_at
FROM time_entries e
LEFT JOIN jira_issues i ON i.organization_id = e.organization_id AND i.jira_issue_id = e.jira_issue_id
LEFT JOIN activities a ON a.id = e.activity_id
LEFT JOIN external_links l ON l.time_entry_id = e.id AND l.provider = 'jira'
WHERE e.user_id = @user_id
  AND e.deleted_at IS NULL
  AND e.started_at < @range_end::timestamptz
  AND coalesce(e.ended_at, now()) > @range_start::timestamptz
ORDER BY e.started_at;

-- name: GetTimeEntryView :one
SELECT sqlc.embed(e),
       i.key        AS issue_key,
       i.summary    AS issue_summary,
       i.project_key AS issue_project_key,
       a.name       AS activity_name,
       l.sync_status    AS jira_sync_status,
       l.error_code     AS jira_sync_error_code,
       l.last_error     AS jira_sync_error,
       l.last_synced_at AS jira_synced_at
FROM time_entries e
LEFT JOIN jira_issues i ON i.organization_id = e.organization_id AND i.jira_issue_id = e.jira_issue_id
LEFT JOIN activities a ON a.id = e.activity_id
LEFT JOIN external_links l ON l.time_entry_id = e.id AND l.provider = 'jira'
WHERE e.id = @id AND e.user_id = @user_id AND e.deleted_at IS NULL;

-- name: LockTimeEntry :one
-- Lê o lançamento da pessoa travando a linha até o fim da transação, para
-- conferir a versão (If-Match) antes de alterar.
SELECT * FROM time_entries
WHERE id = @id AND user_id = @user_id AND deleted_at IS NULL
FOR UPDATE;

-- name: UpdateTimeEntry :one
-- Troca alvo, horário e descrição. O gatilho sobe a versão.
UPDATE time_entries SET
    jira_issue_id = sqlc.narg('jira_issue_id'),
    activity_id   = sqlc.narg('activity_id'),
    started_at    = @started_at,
    ended_at      = sqlc.narg('ended_at'),
    description   = @description
WHERE id = @id AND user_id = @user_id AND deleted_at IS NULL
RETURNING *;

-- name: GetActivityForEntry :one
-- Atividade da organização da pessoa, para validar o alvo de um lançamento.
SELECT id, name, active FROM activities
WHERE id = @id AND organization_id = @organization_id;
