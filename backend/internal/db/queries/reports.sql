-- name: ListReportTeamUserIDs :many
-- Quem a pessoa enxerga nos relatórios sem ser admin: ela mesma e os membros
-- das equipes em que é gestora, sempre dentro da organização.
SELECT u.id FROM users u
WHERE u.organization_id = @organization_id
  AND (u.id = @user_id OR u.id IN (
        SELECT tm.user_id FROM team_members tm
        JOIN team_members mgr ON mgr.team_id = tm.team_id
        WHERE mgr.user_id = @user_id AND mgr.is_manager))
ORDER BY u.id;

-- name: ReportHours :many
-- Minutos por pessoa e alvo (issue ou atividade) no intervalo [from, to),
-- já com projeto e épico. Cada lançamento é cortado nas bordas do intervalo e
-- arredondado para minutos inteiros como duration_min; o timer rodando não
-- entra. Os outros agrupamentos (projeto, épico) são somas destas linhas.
--
-- Épico: a própria issue, se for épico; senão o pai. Se o pai está na cópia
-- local e não é épico, a issue é subtarefa e o épico é o avô. Pai fora da cópia
-- local conta como épico (é o caso comum: história -> épico).
WITH entries AS (
    SELECT t.user_id, t.jira_issue_id, t.activity_id,
           (extract(epoch FROM (least(t.ended_at, @range_end::timestamptz)
                              - greatest(t.started_at, @range_start::timestamptz))) / 60)::integer AS minutes
    FROM time_entries t
    WHERE t.organization_id = @organization_id
      AND t.deleted_at IS NULL
      AND t.ended_at IS NOT NULL
      AND t.started_at < @range_end::timestamptz
      AND t.ended_at > @range_start::timestamptz
      AND (@all_users::boolean OR t.user_id = ANY(@user_ids::uuid[]))
)
SELECT e.user_id,
       u.name                            AS user_name,
       u.email                           AS user_email,
       i.key                             AS issue_key,
       i.summary                         AS issue_summary,
       i.project_key                     AS project_key,
       i.project_name                    AS project_name,
       coalesce(ek.epic_key, '')::text   AS epic_key, -- '' = sem épico
       epic.summary                      AS epic_summary,
       e.activity_id,
       a.name                            AS activity_name,
       sum(e.minutes)::bigint            AS minutes,
       count(*)::bigint                  AS entry_count
FROM entries e
JOIN users u ON u.id = e.user_id
LEFT JOIN jira_issues i ON i.organization_id = @organization_id AND i.jira_issue_id = e.jira_issue_id
LEFT JOIN jira_issues p ON p.organization_id = @organization_id AND p.key = i.parent_key
LEFT JOIN LATERAL (
    SELECT CASE
        WHEN lower(i.issue_type) IN ('epic', 'épico') THEN i.key
        WHEN i.parent_key IS NULL THEN NULL
        WHEN p.key IS NULL THEN i.parent_key
        WHEN lower(p.issue_type) IN ('epic', 'épico') THEN p.key
        ELSE p.parent_key
    END AS epic_key
) ek ON true
LEFT JOIN jira_issues epic ON epic.organization_id = @organization_id AND epic.key = ek.epic_key
LEFT JOIN activities a ON a.id = e.activity_id
WHERE (@project_key::text = '' OR i.project_key = @project_key::text)
GROUP BY e.user_id, u.name, u.email, i.key, i.summary, i.project_key, i.project_name,
         ek.epic_key, epic.summary, e.activity_id, a.name;
