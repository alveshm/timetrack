-- name: GetIntegrationConnection :one
SELECT * FROM integration_connections
WHERE user_id = @user_id AND provider = @provider;

-- name: LockIntegrationConnection :one
-- Lê a conexão travando a linha, para renovar o token uma vez só quando duas
-- requisições da mesma pessoa chegam juntas (a Atlassian gira o refresh token:
-- o antigo deixa de valer quando o novo é emitido).
SELECT * FROM integration_connections
WHERE user_id = @user_id AND provider = @provider
FOR UPDATE;

-- name: UpsertIntegrationConnection :one
INSERT INTO integration_connections (
    organization_id, user_id, provider, external_account_id, display_name,
    site_id, site_url, site_name, scopes,
    access_token_enc, refresh_token_enc, access_expires_at
) VALUES (
    @organization_id, @user_id, @provider, @external_account_id, @display_name,
    @site_id, @site_url, @site_name, @scopes,
    @access_token_enc, @refresh_token_enc, @access_expires_at
)
ON CONFLICT (user_id, provider) DO UPDATE SET
    external_account_id = EXCLUDED.external_account_id,
    display_name        = EXCLUDED.display_name,
    site_id             = EXCLUDED.site_id,
    site_url            = EXCLUDED.site_url,
    site_name           = EXCLUDED.site_name,
    scopes              = EXCLUDED.scopes,
    access_token_enc    = EXCLUDED.access_token_enc,
    refresh_token_enc   = EXCLUDED.refresh_token_enc,
    access_expires_at   = EXCLUDED.access_expires_at,
    status              = 'active',
    last_error          = '',
    last_refreshed_at   = NULL
RETURNING *;

-- name: UpdateIntegrationTokens :exec
UPDATE integration_connections
SET access_token_enc  = @access_token_enc,
    refresh_token_enc = @refresh_token_enc,
    access_expires_at = @access_expires_at,
    status            = 'active',
    last_error        = '',
    last_refreshed_at = now()
WHERE id = @id;

-- name: MarkIntegrationNeedsReauth :exec
UPDATE integration_connections
SET status = 'needs_reauth', last_error = @last_error
WHERE id = @id;

-- name: DeleteIntegrationConnection :one
DELETE FROM integration_connections
WHERE user_id = @user_id AND provider = @provider
RETURNING id;

-- name: SetOrganizationJiraSite :one
-- Liga a organização a um site Jira na primeira conexão. Depois disso só
-- aceita o mesmo site (devolve o que já estava gravado).
UPDATE organizations
SET jira_cloud_id = coalesce(jira_cloud_id, @jira_cloud_id)
WHERE id = @id
RETURNING jira_cloud_id;

-- name: SetUserJiraAccount :exec
UPDATE users SET jira_account_id = @jira_account_id WHERE id = @id;

-- name: CreateOAuthRequest :exec
INSERT INTO oauth_requests (state, user_id, provider, return_to, expires_at)
VALUES (@state, @user_id, @provider, @return_to, @expires_at);

-- name: TakeOAuthRequest :one
-- Consome o pedido: cada state vale uma vez só.
DELETE FROM oauth_requests
WHERE state = @state AND expires_at > now()
RETURNING *;

-- name: DeleteExpiredOAuthRequests :execrows
DELETE FROM oauth_requests WHERE expires_at <= now();
