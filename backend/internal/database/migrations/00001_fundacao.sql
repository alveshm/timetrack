-- Extensões e funções usadas por todas as tabelas.

-- +goose Up
-- btree_gist permite combinar "=" e "&&" num EXCLUDE USING gist (sem sobreposição
-- de blocos da mesma pessoa em time_entries).
CREATE EXTENSION IF NOT EXISTS btree_gist;

-- UUID versão 7 (RFC 9562): os primeiros 48 bits são o horário em milissegundos,
-- então as chaves crescem em ordem e o índice primário não se fragmenta.
-- O Postgres 16 ainda não tem uuidv7() nativo (chega no 18).
-- +goose StatementBegin
CREATE FUNCTION uuid_generate_v7() RETURNS uuid
LANGUAGE sql VOLATILE PARALLEL SAFE AS $$
    SELECT encode(
        set_bit(
            set_bit(
                overlay(uuid_send(gen_random_uuid())
                        PLACING substring(int8send((extract(epoch FROM clock_timestamp()) * 1000)::bigint) FROM 3)
                        FROM 1 FOR 6),
                52, 1),
            53, 1),
        'hex')::uuid;
$$;
-- +goose StatementEnd

-- Mantém updated_at em dia em toda atualização.
-- +goose StatementBegin
CREATE FUNCTION set_updated_at() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.updated_at := now();
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION set_updated_at();
DROP FUNCTION uuid_generate_v7();
DROP EXTENSION IF EXISTS btree_gist;
