-- name: ListPendingWorklogEntries :many
-- Lançamentos que o Jira ainda não tem na versão atual, os mais antigos primeiro.
SELECT time_entry_id FROM external_links
WHERE provider = 'jira' AND sync_status = 'pending'
ORDER BY updated_at
LIMIT @max_rows;

-- name: RequeueReconnectedWorklogs :execrows
-- Envios parados porque a pessoa não tinha o Jira conectado voltam para a fila
-- quando ela conecta de novo.
UPDATE external_links l
SET sync_status = 'pending', attempts = 0, error_code = '', last_error = ''
FROM time_entries e
JOIN integration_connections c ON c.user_id = e.user_id AND c.provider = 'jira' AND c.status = 'active'
WHERE l.time_entry_id = e.id
  AND l.provider = 'jira'
  AND l.sync_status = 'failed'
  AND l.error_code IN ('not_connected', 'needs_reauth')
  AND c.updated_at > l.updated_at;

-- name: GetWorklogSyncState :one
-- O lançamento (mesmo apagado) e o seu worklog, para o worker decidir o que
-- fazer no Jira.
SELECT l.external_id, l.external_parent_id, l.sync_status, l.attempts,
       e.organization_id, e.user_id, e.jira_issue_id, e.started_at, e.ended_at,
       e.description, e.deleted_at, e.version
FROM external_links l
JOIN time_entries e ON e.id = l.time_entry_id
WHERE l.time_entry_id = @time_entry_id AND l.provider = 'jira';

-- name: SetWorklogTarget :exec
-- Grava onde o worklog está (ou vai ser criado) no Jira.
UPDATE external_links
SET external_id = sqlc.narg('external_id'), external_parent_id = sqlc.narg('external_parent_id')
WHERE time_entry_id = @time_entry_id AND provider = 'jira';

-- name: MarkWorklogSynced :one
-- Fecha um envio. Se o lançamento mudou enquanto o Jira respondia (a versão
-- não é mais a enviada), o gatilho já o deixou pendente e ele fica assim.
UPDATE external_links l
SET synced_version = @version::integer,
    last_synced_at = now(),
    attempts = 0,
    error_code = '',
    last_error = '',
    sync_status = CASE WHEN e.version = @version::integer THEN 'synced' ELSE 'pending' END
FROM time_entries e
WHERE e.id = l.time_entry_id AND l.time_entry_id = @time_entry_id AND l.provider = 'jira'
RETURNING l.sync_status;

-- name: MarkWorklogAttemptFailed :exec
-- Uma tentativa falhou e o job vai tentar de novo: continua pendente.
UPDATE external_links
SET attempts = attempts + 1, error_code = @error_code, last_error = @last_error
WHERE time_entry_id = @time_entry_id AND provider = 'jira' AND sync_status = 'pending';

-- name: MarkWorklogFailed :exec
-- O envio parou. Só vale se o lançamento não mudou desde a leitura: uma
-- mudança nova merece uma tentativa nova.
UPDATE external_links l
SET sync_status = 'failed', attempts = l.attempts + 1, error_code = @error_code, last_error = @last_error
FROM time_entries e
WHERE e.id = l.time_entry_id AND l.time_entry_id = @time_entry_id AND l.provider = 'jira'
  AND l.sync_status = 'pending' AND e.version = @version::integer;

-- name: RetryWorklog :one
-- Reenviar: o lançamento da pessoa volta para a fila, mesmo que o Jira já o
-- tenha (serve para refazer um worklog apagado à mão no Jira).
UPDATE external_links l
SET sync_status = 'pending', attempts = 0, error_code = '', last_error = ''
FROM time_entries e
WHERE e.id = l.time_entry_id AND l.time_entry_id = @time_entry_id AND l.provider = 'jira'
  AND e.user_id = @user_id AND e.ended_at IS NOT NULL
  AND (e.jira_issue_id IS NOT NULL OR l.external_id IS NOT NULL)
RETURNING l.time_entry_id;

-- name: ListFailedWorklogs :many
-- Envios parados da pessoa, os mais recentes primeiro, para a tela da
-- integração.
SELECT sqlc.embed(l),
       e.started_at, e.ended_at, e.duration_min, e.deleted_at,
       i.key     AS issue_key,
       i.summary AS issue_summary,
       i.project_key AS issue_project_key
FROM external_links l
JOIN time_entries e ON e.id = l.time_entry_id
LEFT JOIN jira_issues i ON i.organization_id = e.organization_id AND i.jira_issue_id = e.jira_issue_id
WHERE e.user_id = @user_id AND l.provider = 'jira' AND l.sync_status = 'failed'
ORDER BY e.started_at DESC
LIMIT @max_rows;

-- name: CountWorklogsByStatus :many
SELECT l.sync_status, count(*)::integer AS total
FROM external_links l
JOIN time_entries e ON e.id = l.time_entry_id
WHERE e.user_id = @user_id AND l.provider = 'jira'
GROUP BY l.sync_status;
