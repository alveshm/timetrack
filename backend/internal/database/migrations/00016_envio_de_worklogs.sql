-- Envio de worklogs ao Jira (M13).
--
-- Cada lançamento numa issue do Jira vira um worklog na issue, com a conta de
-- quem lançou. external_links é a caixa de saída (outbox): um gatilho em
-- time_entries marca o lançamento como pendente na mesma transação que o
-- grava, venha a mudança da API, do timer, de um job ou de qualquer rota nova.
-- O worker pega os pendentes, chama o Jira e grava o id do worklog aqui.
--
-- O sistema de horas é a fonte da verdade; o Jira recebe cópias. Nada aqui
-- muda time_entries, então as travas da aprovação semanal (M15) não mudam.

-- +goose Up
CREATE TABLE external_links (
    id                 uuid        PRIMARY KEY DEFAULT uuid_generate_v7(),
    organization_id    uuid        NOT NULL REFERENCES organizations (id),
    time_entry_id      uuid        NOT NULL REFERENCES time_entries (id) ON DELETE CASCADE,
    provider           text        NOT NULL CHECK (provider IN ('jira')),
    -- Id do worklog no Jira. Vazio enquanto nada foi criado (ou depois de
    -- apagado).
    external_id        text,
    -- Issue (id numérico) onde o worklog mora. Preenchida antes de pedir a
    -- criação: com external_id vazio, quer dizer que um POST pode ter chegado
    -- ao Jira sem a resposta chegar aqui, e o worker procura o worklog pela
    -- propriedade antes de criar outro.
    external_parent_id text,
    -- pending: o Jira ainda não tem a versão atual do lançamento.
    -- synced: o Jira tem a versão synced_version.
    -- failed: o envio parou e precisa de alguém (error_code diz o motivo).
    sync_status        text        NOT NULL DEFAULT 'pending'
                                   CHECK (sync_status IN ('pending', 'synced', 'failed')),
    synced_version     integer,
    -- Tentativas desde a última mudança do lançamento ou reenvio.
    attempts           integer     NOT NULL DEFAULT 0,
    error_code         text        NOT NULL DEFAULT '',
    last_error         text        NOT NULL DEFAULT '',
    last_synced_at     timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    UNIQUE (time_entry_id, provider)
);
CREATE INDEX external_links_pending_idx ON external_links (updated_at)
    WHERE sync_status = 'pending';
CREATE INDEX external_links_failed_idx ON external_links (organization_id)
    WHERE sync_status = 'failed';
CREATE TRIGGER external_links_updated_at BEFORE UPDATE ON external_links
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Marca o lançamento como pendente quando muda algo que o worklog mostra
-- (issue, início, fim, descrição) ou quando ele é apagado. Trecho aberto do
-- timer nunca vai: ele entra quando fecha (pause ou parar). Lançamento de
-- atividade interna só interessa se já teve worklog (trocou de issue para
-- atividade): aí o worklog precisa sair do Jira.
-- +goose StatementBegin
CREATE FUNCTION time_entries_mark_worklog_pending() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.ended_at IS NULL THEN
        RETURN NULL;
    END IF;
    IF TG_OP = 'UPDATE' AND
       (NEW.jira_issue_id, NEW.started_at, NEW.ended_at, NEW.description, NEW.deleted_at)
       IS NOT DISTINCT FROM
       (OLD.jira_issue_id, OLD.started_at, OLD.ended_at, OLD.description, OLD.deleted_at) THEN
        RETURN NULL;
    END IF;

    IF NEW.jira_issue_id IS NOT NULL AND NEW.deleted_at IS NULL THEN
        INSERT INTO external_links (organization_id, time_entry_id, provider)
        VALUES (NEW.organization_id, NEW.id, 'jira')
        ON CONFLICT (time_entry_id, provider) DO UPDATE
            SET sync_status = 'pending', attempts = 0, error_code = '', last_error = '';
    ELSE
        UPDATE external_links
            SET sync_status = 'pending', attempts = 0, error_code = '', last_error = ''
        WHERE time_entry_id = NEW.id AND provider = 'jira';
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER time_entries_mark_worklog_pending AFTER INSERT OR UPDATE ON time_entries
    FOR EACH ROW EXECUTE FUNCTION time_entries_mark_worklog_pending();

-- Lançamentos de issue que já existiam antes desta migração entram na fila.
INSERT INTO external_links (organization_id, time_entry_id, provider)
SELECT organization_id, id, 'jira' FROM time_entries
WHERE jira_issue_id IS NOT NULL AND ended_at IS NOT NULL AND deleted_at IS NULL;

-- +goose Down
DROP TRIGGER time_entries_mark_worklog_pending ON time_entries;
DROP FUNCTION time_entries_mark_worklog_pending();
DROP TABLE external_links;
