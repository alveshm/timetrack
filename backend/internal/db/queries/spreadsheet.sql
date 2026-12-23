-- Planilha de horas. Toda query filtra pela pessoa da sessão.

-- name: GetSpreadsheetTemplate :one
SELECT * FROM spreadsheet_templates WHERE user_id = @user_id;

-- name: PutSpreadsheetTemplate :exec
INSERT INTO spreadsheet_templates (user_id, organization_id, file_name, content)
VALUES (@user_id, @organization_id, @file_name, @content)
ON CONFLICT (user_id) DO UPDATE SET
    file_name   = EXCLUDED.file_name,
    content     = EXCLUDED.content,
    uploaded_at = now();

-- name: DeleteSpreadsheetTemplate :exec
DELETE FROM spreadsheet_templates WHERE user_id = @user_id;

-- name: ListSpreadsheetLinks :many
SELECT * FROM spreadsheet_links WHERE user_id = @user_id;

-- name: PutSpreadsheetLink :exec
INSERT INTO spreadsheet_links (user_id, kind, ref, project_name)
VALUES (@user_id, @kind, @ref, @project_name)
ON CONFLICT (user_id, kind, ref) DO UPDATE SET project_name = EXCLUDED.project_name;

-- name: DeleteSpreadsheetLink :exec
DELETE FROM spreadsheet_links WHERE user_id = @user_id AND kind = @kind AND ref = @ref;

-- name: ListSpreadsheetEntries :many
-- Lançamentos fechados da pessoa que tocam [from, to), com o que a planilha
-- mostra. O épico segue a mesma regra de ReportHours.
SELECT t.started_at,
       t.ended_at::timestamptz AS ended_at,
       t.description,
       i.key          AS issue_key,
       i.summary      AS issue_summary,
       i.project_key  AS project_key,
       i.project_name AS project_name,
       epic.summary   AS epic_summary,
       t.activity_id,
       a.name         AS activity_name
FROM time_entries t
LEFT JOIN jira_issues i ON i.organization_id = t.organization_id AND i.jira_issue_id = t.jira_issue_id
LEFT JOIN jira_issues p ON p.organization_id = t.organization_id AND p.key = i.parent_key
LEFT JOIN jira_issues epic ON epic.organization_id = t.organization_id AND epic.key = CASE
    WHEN lower(i.issue_type) IN ('epic', 'épico') THEN i.key
    WHEN p.key IS NULL OR lower(p.issue_type) IN ('epic', 'épico') THEN i.parent_key
    ELSE p.parent_key
END
LEFT JOIN activities a ON a.id = t.activity_id
WHERE t.user_id = @user_id
  AND t.deleted_at IS NULL
  AND t.ended_at IS NOT NULL
  AND t.started_at < @range_end::timestamptz
  AND t.ended_at > @range_start::timestamptz
ORDER BY t.started_at;
