-- name: LockTimer :exec
-- Serializa as operações de timer da mesma pessoa (duas abas apertando play ao
-- mesmo tempo, ou a API e o job de timer esquecido) até o fim da transação.
SELECT pg_advisory_xact_lock(hashtextextended('timer:' || @lock_key::text, 0));

-- name: GetTimer :one
SELECT * FROM timers WHERE user_id = @user_id;

-- name: UpsertTimer :one
INSERT INTO timers (
    user_id, organization_id, jira_issue_id, activity_id, description, session_started_at
) VALUES (
    @user_id, @organization_id, sqlc.narg('jira_issue_id'), sqlc.narg('activity_id'), @description, @session_started_at
)
ON CONFLICT (user_id) DO UPDATE SET
    organization_id       = EXCLUDED.organization_id,
    jira_issue_id         = EXCLUDED.jira_issue_id,
    activity_id           = EXCLUDED.activity_id,
    description           = EXCLUDED.description,
    session_started_at    = EXCLUDED.session_started_at,
    forgotten_notified_at = NULL,
    auto_paused_at        = NULL,
    updated_at            = now()
RETURNING *;

-- name: DeleteTimer :exec
DELETE FROM timers WHERE user_id = @user_id;

-- name: GetOpenTimerView :one
-- Trecho aberto da pessoa, com a issue ou a atividade.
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
WHERE e.user_id = @user_id AND e.ended_at IS NULL AND e.deleted_at IS NULL;

-- name: GetTimerTarget :one
-- Issue ou atividade do timer pausado, para a barra.
SELECT i.key        AS issue_key,
       i.summary    AS issue_summary,
       i.project_key AS issue_project_key,
       a.name       AS activity_name
FROM timers t
LEFT JOIN jira_issues i ON i.organization_id = t.organization_id AND i.jira_issue_id = t.jira_issue_id
LEFT JOIN activities a ON a.id = t.activity_id
WHERE t.user_id = @user_id;

-- name: SumTimerSegments :one
-- Segundos dos trechos fechados do timer na mesma issue (ou atividade) desde
-- o início da sessão.
SELECT coalesce(sum(extract(epoch FROM (ended_at - started_at))), 0)::bigint AS seconds
FROM time_entries
WHERE user_id = @user_id
  AND source = 'timer'
  AND deleted_at IS NULL
  AND ended_at IS NOT NULL
  AND started_at >= @since::timestamptz
  AND jira_issue_id IS NOT DISTINCT FROM sqlc.narg('jira_issue_id')
  AND activity_id IS NOT DISTINCT FROM sqlc.narg('activity_id');

-- name: MarkTimerForgotten :execrows
UPDATE timers SET forgotten_notified_at = now(), updated_at = now()
WHERE user_id = @user_id AND forgotten_notified_at IS NULL;

-- name: MarkTimerAutoPaused :execrows
UPDATE timers SET auto_paused_at = now(), updated_at = now()
WHERE user_id = @user_id;

-- name: ListOpenTimers :many
-- Trechos abertos que começaram antes de @started_before, com o fuso da pessoa,
-- para o job de timer esquecido.
SELECT e.id, e.user_id, e.organization_id, e.started_at, u.timezone,
       t.forgotten_notified_at
FROM time_entries e
JOIN users u ON u.id = e.user_id
LEFT JOIN timers t ON t.user_id = e.user_id
WHERE e.ended_at IS NULL AND e.deleted_at IS NULL
  AND e.started_at < @started_before::timestamptz
ORDER BY e.started_at;
