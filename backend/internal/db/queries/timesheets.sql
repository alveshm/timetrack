-- Aprovação semanal (M15). A semana vai de week_start 00:00 até a segunda
-- seguinte 00:00, no fuso guardado (ou no da pessoa, se a semana não foi
-- enviada). As contas de fuso ficam no SQL, iguais às do gatilho de trava.

-- name: LockPersonWeeks :exec
-- Trava exclusiva das semanas da pessoa até o fim da transação. O gatilho de
-- time_entries pega a mesma trava compartilhada.
SELECT pg_advisory_xact_lock(15, hashtext(sqlc.arg(user_id)::uuid::text));

-- name: GetTimesheet :one
SELECT * FROM timesheets
WHERE user_id = @user_id AND week_start = @week_start;

-- name: SubmitTimesheet :one
-- Envia a semana (de novo, se tinha sido devolvida).
INSERT INTO timesheets (organization_id, user_id, week_start, timezone, status)
VALUES (@organization_id, @user_id, @week_start, @timezone, 'submitted')
ON CONFLICT (user_id, week_start) DO UPDATE SET
    timezone     = EXCLUDED.timezone,
    status       = 'submitted',
    submitted_at = now(),
    decided_at   = NULL,
    decided_by   = NULL,
    comment      = ''
RETURNING *;

-- name: DecideTimesheet :one
UPDATE timesheets SET
    status     = @status,
    decided_at = now(),
    decided_by = @decided_by,
    comment    = @comment
WHERE id = @id
RETURNING *;

-- name: DeleteTimesheet :exec
DELETE FROM timesheets WHERE id = @id;

-- name: SetWeekEntriesStatus :execrows
UPDATE time_entries SET status = @status
WHERE user_id = @user_id
  AND deleted_at IS NULL
  AND started_at >= (sqlc.arg(week_start)::date::timestamp AT TIME ZONE sqlc.arg(timezone)::text)
  AND started_at < ((sqlc.arg(week_start)::date + 7)::timestamp AT TIME ZONE sqlc.arg(timezone)::text);

-- name: ListWeekEntryViews :many
-- Blocos que começam na semana, com a issue ou a atividade, para a revisão.
SELECT sqlc.embed(e),
       i.key         AS issue_key,
       i.summary     AS issue_summary,
       i.project_key AS issue_project_key,
       a.name        AS activity_name,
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
  AND e.started_at >= (sqlc.arg(week_start)::date::timestamp AT TIME ZONE sqlc.arg(timezone)::text)
  AND e.started_at < ((sqlc.arg(week_start)::date + 7)::timestamp AT TIME ZONE sqlc.arg(timezone)::text)
ORDER BY e.started_at;

-- name: ListManagedUserIDs :many
-- Mesma regra dos relatórios (M10): a pessoa e os membros das equipes em que
-- ela é gestora, dentro da organização. Admin enxerga a organização toda e
-- não precisa desta lista.
SELECT u.id FROM users u
WHERE u.organization_id = @organization_id
  AND (u.id = @user_id OR u.id IN (
        SELECT tm.user_id FROM team_members tm
        JOIN team_members mgr ON mgr.team_id = tm.team_id
        WHERE mgr.user_id = @user_id AND mgr.is_manager))
ORDER BY u.id;

-- name: GetPersonInOrganization :one
SELECT u.id, u.name, u.email, u.timezone
FROM users u
WHERE u.organization_id = @organization_id AND u.id = @user_id;

-- name: ListReviewableWeeks :many
-- A semana de cada pessoa que quem pede pode revisar (menos ela mesma), com
-- situação e total de minutos.
SELECT u.id, u.name, u.email,
       coalesce(t.timezone, u.timezone)::text AS timezone,
       t.status AS status,
       t.submitted_at,
       t.decided_at,
       t.comment,
       (SELECT coalesce(sum(e.duration_min), 0)
        FROM time_entries e
        WHERE e.user_id = u.id
          AND e.deleted_at IS NULL
          AND e.started_at >= (sqlc.arg(week_start)::date::timestamp AT TIME ZONE coalesce(t.timezone, u.timezone))
          AND e.started_at < ((sqlc.arg(week_start)::date + 7)::timestamp AT TIME ZONE coalesce(t.timezone, u.timezone))
       )::int AS total_min
FROM users u
LEFT JOIN timesheets t ON t.user_id = u.id AND t.week_start = sqlc.arg(week_start)::date
WHERE u.organization_id = @organization_id
  AND u.id <> sqlc.arg(reviewer_id)::uuid
  AND (u.active OR t.id IS NOT NULL)
  AND (sqlc.arg(all_users)::boolean OR u.id = ANY(sqlc.arg(user_ids)::uuid[]))
ORDER BY u.name, u.id;

-- name: GetClosedPeriod :one
SELECT * FROM closed_periods WHERE organization_id = @organization_id;

-- name: SetClosedPeriod :one
INSERT INTO closed_periods (organization_id, closed_through, updated_by)
VALUES (@organization_id, @closed_through, @updated_by)
ON CONFLICT (organization_id) DO UPDATE SET
    closed_through = EXCLUDED.closed_through,
    updated_by     = EXCLUDED.updated_by,
    updated_at     = now()
RETURNING *;

-- name: DeleteClosedPeriod :execrows
DELETE FROM closed_periods WHERE organization_id = @organization_id;
