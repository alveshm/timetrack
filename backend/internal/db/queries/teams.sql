-- Equipes e membros (M07). Toda query filtra pela organização da sessão.

-- name: ListTeams :many
SELECT * FROM teams
WHERE organization_id = @organization_id
ORDER BY name, id;

-- name: GetTeam :one
SELECT * FROM teams
WHERE organization_id = @organization_id AND id = @id;

-- name: CreateTeam :one
INSERT INTO teams (organization_id, name)
VALUES (@organization_id, @name)
RETURNING *;

-- name: RenameTeam :one
UPDATE teams SET name = @name
WHERE organization_id = @organization_id AND id = @id
RETURNING *;

-- name: DeleteTeam :execrows
DELETE FROM teams
WHERE organization_id = @organization_id AND id = @id;

-- name: ListTeamMembers :many
-- Membros de todas as equipes da organização, para montar a lista de uma vez.
SELECT tm.team_id, tm.user_id, tm.is_manager, u.name, u.email
FROM team_members tm
JOIN teams t ON t.id = tm.team_id
JOIN users u ON u.id = tm.user_id
WHERE t.organization_id = @organization_id
ORDER BY u.name, u.id;

-- name: UpsertTeamMember :execrows
-- Põe a pessoa na equipe ou muda is_manager. Não faz nada (0 linhas) se a
-- equipe ou a pessoa não forem da organização.
INSERT INTO team_members (team_id, user_id, is_manager)
SELECT t.id, u.id, @is_manager
FROM teams t
JOIN users u ON u.organization_id = t.organization_id
WHERE t.organization_id = @organization_id AND t.id = @team_id AND u.id = @user_id
ON CONFLICT (team_id, user_id) DO UPDATE SET is_manager = EXCLUDED.is_manager;

-- name: DeleteTeamMember :execrows
DELETE FROM team_members tm
USING teams t
WHERE t.id = tm.team_id
  AND t.organization_id = @organization_id
  AND tm.team_id = @team_id
  AND tm.user_id = @user_id;
