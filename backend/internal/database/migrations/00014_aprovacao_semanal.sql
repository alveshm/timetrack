-- Aprovação semanal (M15).
--
-- A pessoa envia a semana; um gestor da equipe dela (team_members.is_manager)
-- ou um admin aprova ou devolve com um comentário. Semana enviada ou aprovada
-- fica travada: nenhum lançamento entra, muda ou sai dela até ser devolvida.
-- O admin também fecha períodos: tudo até uma data fica travado para todos.
--
-- Quem garante as travas é o banco (gatilho em time_entries), para valerem
-- também para o timer, os jobs e qualquer rota nova, não só para /time-entries.

-- +goose Up

-- Uma linha por pessoa e semana enviada. Semana sem linha é rascunho.
CREATE TABLE timesheets (
    id              uuid        PRIMARY KEY DEFAULT uuid_generate_v7(),
    organization_id uuid        NOT NULL REFERENCES organizations (id),
    user_id         uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- Segunda-feira da semana, no fuso da pessoa.
    week_start      date        NOT NULL CHECK (extract(isodow FROM week_start) = 1),
    -- Fuso usado no envio: a semana vai de week_start 00:00 até a segunda
    -- seguinte 00:00 nesse fuso. Guardado para a trava não mudar se a pessoa
    -- trocar de fuso depois.
    timezone        text        NOT NULL,
    status          text        NOT NULL CHECK (status IN ('submitted', 'approved', 'returned')),
    submitted_at    timestamptz NOT NULL DEFAULT now(),
    decided_at      timestamptz,
    decided_by      uuid        REFERENCES users (id),
    -- Motivo da devolução (ou observação da aprovação).
    comment         text        NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, week_start)
);
CREATE INDEX timesheets_org_week_idx ON timesheets (organization_id, week_start);
CREATE TRIGGER timesheets_updated_at BEFORE UPDATE ON timesheets
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Período fechado da organização: lançamentos que começam até closed_through
-- (inclusive, no fuso de cada pessoa) não mudam mais.
CREATE TABLE closed_periods (
    organization_id uuid        PRIMARY KEY REFERENCES organizations (id),
    closed_through  date        NOT NULL,
    updated_by      uuid        REFERENCES users (id),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

-- Confere se um lançamento que começa em p_start pode ser criado, alterado
-- ou excluído. Pega a trava consultiva compartilhada da pessoa: enviar,
-- aprovar e devolver pegam a exclusiva, então um lançamento novo não escapa
-- de um envio que acontece ao mesmo tempo.
-- +goose StatementBegin
CREATE FUNCTION time_entry_assert_unlocked(p_user uuid, p_org uuid, p_start timestamptz) RETURNS void
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_advisory_xact_lock_shared(15, hashtext(p_user::text));

    IF EXISTS (
        SELECT 1 FROM timesheets t
        WHERE t.user_id = p_user
          AND t.status IN ('submitted', 'approved')
          AND p_start >= (t.week_start::timestamp AT TIME ZONE t.timezone)
          AND p_start < ((t.week_start + 7)::timestamp AT TIME ZONE t.timezone)
    ) THEN
        RAISE EXCEPTION 'a semana deste lançamento foi enviada ou aprovada'
            USING ERRCODE = 'check_violation', CONSTRAINT = 'time_entries_week_locked';
    END IF;

    IF EXISTS (
        SELECT 1 FROM closed_periods c
        JOIN users u ON u.id = p_user
        WHERE c.organization_id = p_org
          AND (p_start AT TIME ZONE u.timezone)::date <= c.closed_through
    ) THEN
        RAISE EXCEPTION 'o período deste lançamento está fechado'
            USING ERRCODE = 'check_violation', CONSTRAINT = 'time_entries_period_closed';
    END IF;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION time_entries_check_locks() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        -- Mudar só status, versão ou origem é o próprio fluxo de aprovação
        -- (ou a sincronização): passa.
        IF (NEW.user_id, NEW.jira_issue_id, NEW.activity_id, NEW.started_at,
            NEW.ended_at, NEW.description, NEW.deleted_at)
           IS NOT DISTINCT FROM
           (OLD.user_id, OLD.jira_issue_id, OLD.activity_id, OLD.started_at,
            OLD.ended_at, OLD.description, OLD.deleted_at) THEN
            RETURN NEW;
        END IF;
        PERFORM time_entry_assert_unlocked(OLD.user_id, OLD.organization_id, OLD.started_at);
        IF NEW.started_at IS NOT DISTINCT FROM OLD.started_at AND NEW.user_id = OLD.user_id THEN
            RETURN NEW;
        END IF;
    END IF;
    PERFORM time_entry_assert_unlocked(NEW.user_id, NEW.organization_id, NEW.started_at);
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER time_entries_check_locks BEFORE INSERT OR UPDATE ON time_entries
    FOR EACH ROW EXECUTE FUNCTION time_entries_check_locks();

-- +goose Down
DROP TRIGGER time_entries_check_locks ON time_entries;
DROP FUNCTION time_entries_check_locks();
DROP FUNCTION time_entry_assert_unlocked(uuid, uuid, timestamptz);
DROP TABLE closed_periods;
DROP TABLE timesheets;
