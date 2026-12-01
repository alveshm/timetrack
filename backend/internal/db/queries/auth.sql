-- name: GetOrganizationByEntraTenant :one
SELECT * FROM organizations WHERE entra_tenant_id = @entra_tenant_id;

-- name: EnsureOrganizationForTenant :one
-- Cria a organização do tenant no primeiro login, ou devolve a que já existe.
INSERT INTO organizations (name, default_timezone, entra_tenant_id)
VALUES (@name, @default_timezone, @entra_tenant_id)
ON CONFLICT (entra_tenant_id) DO UPDATE SET entra_tenant_id = EXCLUDED.entra_tenant_id
RETURNING *;

-- name: CountUsersInOrganization :one
SELECT count(*) FROM users WHERE organization_id = @organization_id;

-- name: GetUnlinkedUserByEmail :one
-- Pessoa cadastrada antes (por um admin) que ainda não entrou: liga pelo e-mail.
SELECT * FROM users
WHERE organization_id = @organization_id
  AND lower(email) = lower(@email)
  AND entra_object_id IS NULL;

-- name: UpdateUserFromLogin :one
-- Atualiza o que vem do Entra ID a cada login. role só muda quando o token traz papéis.
UPDATE users
SET entra_object_id = @entra_object_id,
    email = @email,
    name = @name,
    role = coalesce(sqlc.narg('role'), role)
WHERE id = @id
RETURNING *;

-- name: CreateSession :one
INSERT INTO sessions (token_hash, user_id, csrf_token, user_agent, expires_at)
VALUES (@token_hash, @user_id, @csrf_token, @user_agent, @expires_at)
RETURNING *;

-- name: GetSessionByTokenHash :one
-- Sessão válida com a pessoa dona dela. Pessoa desativada não tem sessão válida.
SELECT
    s.id AS session_id,
    s.csrf_token,
    s.created_at AS session_created_at,
    s.last_seen_at,
    s.expires_at,
    u.id AS user_id,
    u.organization_id,
    u.role
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.token_hash = @token_hash
  AND s.expires_at > now()
  AND u.active;

-- name: TouchSession :exec
UPDATE sessions SET last_seen_at = now(), expires_at = @expires_at WHERE id = @id;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE id = @id;

-- name: DeleteUserSessions :exec
DELETE FROM sessions WHERE user_id = @user_id;

-- name: DeleteExpiredSessions :execrows
DELETE FROM sessions WHERE expires_at <= now();

-- name: CreateLoginRequest :exec
INSERT INTO login_requests (state, nonce, code_verifier, return_to, expires_at)
VALUES (@state, @nonce, @code_verifier, @return_to, @expires_at);

-- name: TakeLoginRequest :one
-- Consome o pedido: cada state vale uma vez só.
DELETE FROM login_requests
WHERE state = @state AND expires_at > now()
RETURNING *;

-- name: DeleteExpiredLoginRequests :execrows
DELETE FROM login_requests WHERE expires_at <= now();

-- name: GetUserForPasswordLogin :one
-- Pessoa pelo e-mail para o login com senha (e-mail é único por organização;
-- o sistema tem uma organização só, então pega a mais antiga se houver mais).
SELECT u.* FROM users u
JOIN organizations o ON o.id = u.organization_id
WHERE lower(u.email) = lower(@email)
ORDER BY o.created_at, u.created_at
LIMIT 1;

-- name: RecordFailedLogin :one
-- Conta uma senha errada e trava o login quando passa do limite.
UPDATE users
SET failed_logins = failed_logins + 1,
    locked_until = CASE WHEN failed_logins + 1 >= sqlc.arg('max_attempts')::int
                        THEN sqlc.arg('locked_until')::timestamptz
                        ELSE locked_until END
WHERE id = @id
RETURNING failed_logins, locked_until;

-- name: RecordSuccessfulLogin :exec
UPDATE users SET failed_logins = 0, locked_until = NULL WHERE id = @id;

-- name: SetPasswordHash :exec
UPDATE users SET password_hash = @password_hash WHERE id = @id;

-- name: GetDefaultOrganization :one
-- O sistema atende uma empresa só: a organização padrão é a mais antiga.
SELECT * FROM organizations ORDER BY created_at, id LIMIT 1;

-- name: ClaimOrganizationForTenant :one
-- No primeiro login Microsoft, liga o tenant à organização padrão se ela ainda
-- não tem tenant (por exemplo, criada por um cadastro com senha).
UPDATE organizations
SET entra_tenant_id = @entra_tenant_id
WHERE id = (SELECT id FROM organizations WHERE entra_tenant_id IS NULL ORDER BY created_at, id LIMIT 1)
RETURNING *;

-- name: LockOrganizations :exec
-- Serializa o primeiro acesso (quem cria a organização e quem vira o primeiro admin).
SELECT pg_advisory_xact_lock(7370646);
