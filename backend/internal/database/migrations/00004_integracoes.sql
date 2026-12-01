-- Conexões com sistemas externos (M05: Jira Cloud).
--
-- Cada pessoa autoriza o Jira com a própria conta Atlassian (OAuth 2.0 3LO).
-- Os tokens ficam cifrados com AES-256-GCM pela API (pacote secretbox); a chave
-- mora fora do banco (TOKEN_ENCRYPTION_KEY), então um dump da tabela não dá
-- acesso ao Jira de ninguém.

-- +goose Up
CREATE TABLE integration_connections (
    id                  uuid        PRIMARY KEY DEFAULT uuid_generate_v7(),
    organization_id     uuid        NOT NULL REFERENCES organizations (id),
    user_id             uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    provider            text        NOT NULL CHECK (provider IN ('jira')),
    -- Conta da pessoa no provedor (accountId da Atlassian).
    external_account_id text        NOT NULL,
    display_name        text        NOT NULL DEFAULT '',
    -- Site do provedor: no Jira, o cloudId, a URL e o nome do site.
    site_id             text        NOT NULL,
    site_url            text        NOT NULL,
    site_name           text        NOT NULL DEFAULT '',
    scopes              text[]      NOT NULL DEFAULT '{}',
    access_token_enc    bytea       NOT NULL,
    refresh_token_enc   bytea,
    access_expires_at   timestamptz NOT NULL,
    -- active: tokens válidos. needs_reauth: a Atlassian recusou o refresh token
    -- (a pessoa revogou o acesso ou ficou 90 dias sem uso) e é preciso conectar de novo.
    status              text        NOT NULL DEFAULT 'active'
                                    CHECK (status IN ('active', 'needs_reauth')),
    last_error          text        NOT NULL DEFAULT '',
    last_refreshed_at   timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, provider)
);
CREATE INDEX integration_connections_org_idx ON integration_connections (organization_id, provider);
CREATE TRIGGER integration_connections_updated_at BEFORE UPDATE ON integration_connections
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Pedidos de conexão em andamento: o state do OAuth, ligado à pessoa que
-- começou. Cada linha vale uma vez e por poucos minutos.
CREATE TABLE oauth_requests (
    state      text        PRIMARY KEY,
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    provider   text        NOT NULL,
    return_to  text        NOT NULL DEFAULT '/',
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);
CREATE INDEX oauth_requests_expires_idx ON oauth_requests (expires_at);

-- +goose Down
DROP TABLE oauth_requests;
DROP TABLE integration_connections;
