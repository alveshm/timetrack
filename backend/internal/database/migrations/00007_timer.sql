-- Timer de play e pause (M09).
--
-- Cada trecho entre play e pause já é uma linha de time_entries com
-- source = 'timer' (aberta enquanto roda; o índice time_entries_one_open_timer
-- garante uma por pessoa). Esta tabela guarda só o que o lançamento não guarda:
-- em que issue o timer está pausado (para a barra continuar mostrando a issue
-- depois do pause, em qualquer aba ou aparelho), quando a sessão começou (para
-- somar os trechos) e os avisos do job de timer esquecido. Parar apaga a linha.

-- +goose Up
CREATE TABLE timers (
    user_id               uuid        PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    organization_id       uuid        NOT NULL REFERENCES organizations (id),
    jira_issue_id         text,
    activity_id           uuid        REFERENCES activities (id),
    description           text        NOT NULL DEFAULT '',
    -- Primeiro play nesta issue desde o último parar ou troca de issue.
    session_started_at    timestamptz NOT NULL,
    -- O job avisou que o trecho atual passou do limite (zera a cada play).
    forgotten_notified_at timestamptz,
    -- O job fechou o trecho no fim do dia (zera a cada play).
    auto_paused_at        timestamptz,
    updated_at            timestamptz NOT NULL DEFAULT now(),

    FOREIGN KEY (organization_id, jira_issue_id) REFERENCES jira_issues (organization_id, jira_issue_id),
    CONSTRAINT timers_one_target CHECK (num_nonnulls(jira_issue_id, activity_id) = 1)
);

-- Avisa quem escuta o canal timer_changed (a API, que repassa por Server-Sent
-- Events) que o timer de uma pessoa mudou. O NOTIFY só sai no COMMIT, e
-- avisos iguais na mesma transação viram um só. Vale para a API e para o
-- worker, em qualquer réplica.
-- +goose StatementBegin
CREATE FUNCTION notify_timer_changed() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    uid uuid;
BEGIN
    IF TG_TABLE_NAME = 'time_entries' THEN
        -- Só trechos do timer interessam à barra.
        IF NOT ((TG_OP <> 'DELETE' AND NEW.source = 'timer') OR (TG_OP <> 'INSERT' AND OLD.source = 'timer')) THEN
            RETURN NULL;
        END IF;
    END IF;
    IF TG_OP = 'DELETE' THEN
        uid := OLD.user_id;
    ELSE
        uid := NEW.user_id;
    END IF;
    PERFORM pg_notify('timer_changed', uid::text);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER timers_notify AFTER INSERT OR UPDATE OR DELETE ON timers
    FOR EACH ROW EXECUTE FUNCTION notify_timer_changed();
CREATE TRIGGER time_entries_notify_timer AFTER INSERT OR UPDATE OR DELETE ON time_entries
    FOR EACH ROW EXECUTE FUNCTION notify_timer_changed();

-- O job de timer esquecido procura trechos abertos pela data de início.
CREATE INDEX time_entries_open_timer_started_idx ON time_entries (started_at)
    WHERE ended_at IS NULL AND deleted_at IS NULL;

-- +goose Down
DROP INDEX time_entries_open_timer_started_idx;
DROP TRIGGER time_entries_notify_timer ON time_entries;
DROP TRIGGER timers_notify ON timers;
DROP FUNCTION notify_timer_changed();
DROP TABLE timers;
