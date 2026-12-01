-- name: UpsertJiraIssue :execrows
-- Guarda ou atualiza a cópia local de uma issue. Uma versão mais antiga vinda do
-- Jira não sobrescreve uma mais nova (nesse caso a query afeta 0 linhas).
INSERT INTO jira_issues (
    organization_id, jira_issue_id, key, summary, project_key, project_name,
    issue_type, status_category, parent_key, updated_at
) VALUES (
    @organization_id, @jira_issue_id, @key, @summary, @project_key, @project_name,
    @issue_type, @status_category, sqlc.narg('parent_key'), @updated_at
)
ON CONFLICT (organization_id, jira_issue_id) DO UPDATE SET
    key             = EXCLUDED.key,
    summary         = EXCLUDED.summary,
    project_key     = EXCLUDED.project_key,
    project_name    = EXCLUDED.project_name,
    issue_type      = EXCLUDED.issue_type,
    status_category = EXCLUDED.status_category,
    parent_key      = EXCLUDED.parent_key,
    updated_at      = EXCLUDED.updated_at,
    fetched_at      = now()
WHERE jira_issues.updated_at <= EXCLUDED.updated_at;

-- name: GetJiraIssueByKey :one
SELECT * FROM jira_issues WHERE organization_id = @organization_id AND key = @key;
