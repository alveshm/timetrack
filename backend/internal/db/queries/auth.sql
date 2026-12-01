-- name: GetOrganizationByEntraTenant :one
SELECT * FROM organizations WHERE entra_tenant_id = @entra_tenant_id;

-- name: EnsureOrganizationForTenant :one
-- Cria a organização do tenant no primeiro login, ou devolve a que já existe.
INSERT INTO organizations (name, default_timezone, entra_tenant_id)
VALUES (@name, @default_timezone, @entra_tenant_id)
ON CONFLICT (entra_tenant_id) DO UPDATE SET entra_tenant_id = EXCLUDED.entra_tenant_id
RETURNING *;

-- name: LockOrganization :exec
-- Serializa o primeiro acesso de pessoas da mesma organização (quem é o primeiro admin).
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg('organization_id')::text, 0));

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
