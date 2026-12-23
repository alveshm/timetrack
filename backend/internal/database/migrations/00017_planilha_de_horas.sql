-- Planilha de horas: o modelo .xlsx de cada pessoa e a ligação entre a origem
-- das horas (projeto do Jira, issue ou atividade interna) e o projeto da
-- planilha. O modelo é por pessoa porque traz o nome dela e os meses que ela já
-- preencheu à mão.

-- +goose Up
CREATE TABLE spreadsheet_templates (
    user_id         uuid        PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    organization_id uuid        NOT NULL REFERENCES organizations (id),
    file_name       text        NOT NULL CHECK (file_name <> ''),
    content         bytea       NOT NULL,
    uploaded_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE spreadsheet_links (
    user_id      uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind         text        NOT NULL CHECK (kind IN ('project', 'issue', 'activity')),
    -- Chave do projeto do Jira, chave da issue ou id da atividade.
    ref          text        NOT NULL CHECK (ref <> ''),
    -- Nome como na lista do modelo.
    project_name text        NOT NULL CHECK (project_name <> ''),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, kind, ref)
);
CREATE TRIGGER spreadsheet_links_updated_at BEFORE UPDATE ON spreadsheet_links
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- +goose Down
DROP TABLE spreadsheet_links;
DROP TABLE spreadsheet_templates;
