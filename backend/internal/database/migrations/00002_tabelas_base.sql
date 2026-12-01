-- Tabelas base do MVP (plano, seção "Modelo de dados").
--
-- Ficam para os módulos que as usam: timesheets (M15), integration_connections
-- (M05), external_links (M13), calendar_events_cache e graph_subscriptions (M14),
-- notification_prefs (M16) e sessões de login (M04).
--
-- Convenções: chaves UUID v7, horários em timestamptz (UTC), organization_id em
-- todas as tabelas de negócio, enums como text + CHECK (mais fácil de evoluir que
-- CREATE TYPE), exclusão lógica com deleted_at onde a sincronização precisa saber
-- o que foi apagado.

-- +goose Up
CREATE TABLE organizations (
    id               uuid        PRIMARY KEY DEFAULT uuid_generate_v7(),
    name             text        NOT NULL CHECK (name <> ''),
    default_timezone text        NOT NULL DEFAULT 'America/Sao_Paulo',
    -- Identifica o site Jira Cloud da organização. Preenchido no M05.
    jira_cloud_id    text        UNIQUE,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE TRIGGER organizations_updated_at BEFORE UPDATE ON organizations
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE users (
    id              uuid        PRIMARY KEY DEFAULT uuid_generate_v7(),
    organization_id uuid        NOT NULL REFERENCES organizations (id),
    email           text        NOT NULL CHECK (email <> ''),
    name            text        NOT NULL,
    timezone        text        NOT NULL DEFAULT 'America/Sao_Paulo',
    role            text        NOT NULL DEFAULT 'member'
                                CHECK (role IN ('member', 'manager', 'admin')),
    -- "oid" do Entra ID: identidade estável da pessoa (o e-mail pode mudar).
    entra_object_id text        UNIQUE,
    jira_account_id text,
    active          boolean     NOT NULL DEFAULT true,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX users_org_email_key ON users (organization_id, lower(email));
CREATE UNIQUE INDEX users_org_jira_account_key ON users (organization_id, jira_account_id)
    WHERE jira_account_id IS NOT NULL;
CREATE TRIGGER users_updated_at BEFORE UPDATE ON users
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE teams (
    id              uuid        PRIMARY KEY DEFAULT uuid_generate_v7(),
    organization_id uuid        NOT NULL REFERENCES organizations (id),
    name            text        NOT NULL CHECK (name <> ''),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (organization_id, name)
);
CREATE TRIGGER teams_updated_at BEFORE UPDATE ON teams
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE team_members (
    team_id    uuid        NOT NULL REFERENCES teams (id) ON DELETE CASCADE,
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- Gestores enxergam as horas da equipe (M15).
    is_manager boolean     NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (team_id, user_id)
);
CREATE INDEX team_members_user_idx ON team_members (user_id);

-- Atividades internas, para trabalho sem issue no Jira (reunião interna, treinamento).
CREATE TABLE activities (
    id              uuid        PRIMARY KEY DEFAULT uuid_generate_v7(),
    organization_id uuid        NOT NULL REFERENCES organizations (id),
    name            text        NOT NULL CHECK (name <> ''),
    billable        boolean     NOT NULL DEFAULT false,
    active          boolean     NOT NULL DEFAULT true,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (organization_id, name)
);
CREATE TRIGGER activities_updated_at BEFORE UPDATE ON activities
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Cópia local das issues do Jira usadas ou buscadas. Mostra chave e título no
-- calendário e agrupa relatórios por projeto e épico sem chamar o Jira.
CREATE TABLE jira_issues (
    organization_id uuid        NOT NULL REFERENCES organizations (id),
    -- Id numérico da issue no Jira, como texto. Não muda quando a issue troca de projeto.
    jira_issue_id   text        NOT NULL,
    key             text        NOT NULL,
    summary         text        NOT NULL,
    project_key     text        NOT NULL,
    project_name    text        NOT NULL,
    issue_type      text        NOT NULL,
    status_category text        NOT NULL CHECK (status_category IN ('new', 'indeterminate', 'done')),
    parent_key      text,
    -- Quando a issue mudou no Jira; fetched_at é quando a cópia local foi atualizada.
    updated_at      timestamptz NOT NULL,
    fetched_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (organization_id, jira_issue_id)
);
CREATE UNIQUE INDEX jira_issues_org_key_key ON jira_issues (organization_id, key);
CREATE INDEX jira_issues_project_idx ON jira_issues (organization_id, project_key);

-- Um bloco de tempo de uma pessoa numa issue do Jira ou numa atividade interna.
-- O timer é um bloco com ended_at vazio e source = 'timer'.
CREATE TABLE time_entries (
    id                uuid        PRIMARY KEY DEFAULT uuid_generate_v7(),
    organization_id   uuid        NOT NULL REFERENCES organizations (id),
    user_id           uuid        NOT NULL REFERENCES users (id),
    jira_issue_id     text,
    activity_id       uuid        REFERENCES activities (id),
    started_at        timestamptz NOT NULL,
    ended_at          timestamptz,
    duration_min      integer GENERATED ALWAYS AS
                          ((extract(epoch FROM (ended_at - started_at)) / 60)::integer) STORED,
    description       text        NOT NULL DEFAULT '',
    source            text        NOT NULL DEFAULT 'manual'
                                  CHECK (source IN ('manual', 'calendar', 'timer')),
    calendar_event_id text,
    status            text        NOT NULL DEFAULT 'draft'
                                  CHECK (status IN ('draft', 'submitted', 'approved')),
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    deleted_at        timestamptz,

    FOREIGN KEY (organization_id, jira_issue_id) REFERENCES jira_issues (organization_id, jira_issue_id),
    -- Cada lançamento aponta para exatamente uma issue ou uma atividade.
    CONSTRAINT time_entries_one_target CHECK (num_nonnulls(jira_issue_id, activity_id) = 1),
    CONSTRAINT time_entries_ends_after_start CHECK (ended_at > started_at),
    -- Só o timer fica aberto.
    CONSTRAINT time_entries_open_only_timer CHECK (ended_at IS NOT NULL OR source = 'timer'),
    -- Blocos da mesma pessoa não se sobrepõem. Um timer aberto vale até o infinito,
    -- então nada pode ser lançado depois do início dele enquanto ele roda.
    CONSTRAINT time_entries_no_overlap EXCLUDE USING gist (
        user_id WITH =,
        tstzrange(started_at, ended_at, '[)') WITH &&
    ) WHERE (deleted_at IS NULL)
);
-- No máximo um timer aberto por pessoa.
CREATE UNIQUE INDEX time_entries_one_open_timer ON time_entries (user_id)
    WHERE ended_at IS NULL AND deleted_at IS NULL;
CREATE INDEX time_entries_user_started_idx ON time_entries (user_id, started_at)
    WHERE deleted_at IS NULL;
CREATE INDEX time_entries_issue_idx ON time_entries (organization_id, jira_issue_id)
    WHERE jira_issue_id IS NOT NULL;
CREATE INDEX time_entries_activity_idx ON time_entries (activity_id)
    WHERE activity_id IS NOT NULL;
CREATE TRIGGER time_entries_updated_at BEFORE UPDATE ON time_entries
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Quem alterou o quê e quando: horas aprovadas e ações de admin.
CREATE TABLE audit_log (
    id              uuid        PRIMARY KEY DEFAULT uuid_generate_v7(),
    organization_id uuid        NOT NULL REFERENCES organizations (id),
    -- Vazio quando a ação vem do sistema (um job, por exemplo).
    actor_id        uuid        REFERENCES users (id),
    entity          text        NOT NULL,
    entity_id       uuid        NOT NULL,
    action          text        NOT NULL,
    diff            jsonb       NOT NULL DEFAULT '{}'::jsonb,
    at              timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_log_entity_idx ON audit_log (entity, entity_id, at);

-- +goose Down
DROP TABLE audit_log;
DROP TABLE time_entries;
DROP TABLE jira_issues;
DROP TABLE activities;
DROP TABLE team_members;
DROP TABLE teams;
DROP TABLE users;
DROP TABLE organizations;
