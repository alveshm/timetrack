-- Login e sessões (M04).
--
-- O login é OIDC com o Entra ID (padrão BFF): o navegador só guarda um cookie
-- de sessão opaco, e a sessão mora aqui. No cookie vai um token aleatório; no
-- banco, só o SHA-256 dele, para que um vazamento da tabela não dê acesso.

-- +goose Up

-- "tid" do Entra ID: liga a organização ao tenant Microsoft. Pessoas que entram
-- pela primeira vez caem na organização do tenant delas.
ALTER TABLE organizations ADD COLUMN entra_tenant_id text UNIQUE;

CREATE TABLE sessions (
    id           uuid        PRIMARY KEY DEFAULT uuid_generate_v7(),
    token_hash   bytea       NOT NULL UNIQUE,
    user_id      uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- Token anti-CSRF da sessão: a SPA lê em GET /me e manda no cabeçalho
    -- X-CSRF-Token em toda requisição que altera dados.
    csrf_token   text        NOT NULL,
    user_agent   text        NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    -- Renovado a cada uso até o limite absoluto (created_at + duração máxima).
    expires_at   timestamptz NOT NULL
);
CREATE INDEX sessions_user_idx ON sessions (user_id);
CREATE INDEX sessions_expires_idx ON sessions (expires_at);

-- Pedidos de login em andamento: o que o callback do OIDC precisa conferir.
-- Cada linha vale uma vez e por poucos minutos.
CREATE TABLE login_requests (
    state         text        PRIMARY KEY,
    nonce         text        NOT NULL,
    code_verifier text        NOT NULL,
    return_to     text        NOT NULL DEFAULT '/',
    created_at    timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz NOT NULL
);
CREATE INDEX login_requests_expires_idx ON login_requests (expires_at);

-- +goose Down
DROP TABLE login_requests;
DROP TABLE sessions;
ALTER TABLE organizations DROP COLUMN entra_tenant_id;
