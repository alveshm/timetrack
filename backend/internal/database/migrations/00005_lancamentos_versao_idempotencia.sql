-- API de lançamentos (M06): versão para If-Match e chaves de idempotência.

-- +goose Up

-- Cada alteração de um lançamento sobe a versão. A API devolve a versão no ETag
-- e só aceita PATCH/DELETE com If-Match igual à versão atual, para uma aba não
-- sobrescrever o que outra aba (ou o timer) acabou de mudar.
ALTER TABLE time_entries ADD COLUMN version integer NOT NULL DEFAULT 1;

-- +goose StatementBegin
CREATE FUNCTION bump_version() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.version := OLD.version + 1;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER time_entries_bump_version BEFORE UPDATE ON time_entries
    FOR EACH ROW EXECUTE FUNCTION bump_version();

-- Respostas de requisições com Idempotency-Key. Repetir a mesma requisição com a
-- mesma chave (rede caiu, clique duplo) devolve a resposta guardada em vez de
-- criar de novo. Só sucessos ficam guardados: uma requisição que falhou não
-- mudou nada e pode ser repetida. O worker apaga as chaves com mais de 24 h.
CREATE TABLE idempotency_keys (
    user_id      uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    key          text        NOT NULL CHECK (length(key) BETWEEN 1 AND 255),
    -- Método e rota, para a mesma chave não servir a duas operações diferentes.
    operation    text        NOT NULL,
    -- SHA-256 do corpo: a mesma chave com outro corpo é erro do cliente.
    request_hash bytea       NOT NULL,
    status_code  integer     NOT NULL,
    response     jsonb       NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, key)
);
CREATE INDEX idempotency_keys_created_idx ON idempotency_keys (created_at);

-- +goose Down
DROP TABLE idempotency_keys;
DROP TRIGGER time_entries_bump_version ON time_entries;
DROP FUNCTION bump_version();
ALTER TABLE time_entries DROP COLUMN version;
