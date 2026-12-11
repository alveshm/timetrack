-- Sugestões do Outlook (M14).
--
-- A pessoa conecta a conta Microsoft (OAuth no Microsoft identity platform,
-- escopo Calendars.Read); os tokens ficam em integration_connections com
-- provider 'outlook', cifrados como os do Jira. O worker lê o calendário pelo
-- delta do Microsoft Graph e grava cada reunião como sugestão; a tela mostra as
-- sugestões abertas como blocos tracejados.

-- +goose Up
ALTER TABLE integration_connections DROP CONSTRAINT integration_connections_provider_check;
ALTER TABLE integration_connections ADD CONSTRAINT integration_connections_provider_check
    CHECK (provider IN ('jira', 'outlook'));

-- Estado da leitura do calendário de cada pessoa conectada.
CREATE TABLE outlook_calendars (
    user_id                   uuid        PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    connection_id             uuid        NOT NULL REFERENCES integration_connections (id) ON DELETE CASCADE,
    -- Link do delta do Graph (@odata.deltaLink). Vazio: a próxima leitura é completa.
    delta_link                text,
    -- Janela lida na última leitura completa. O delta só acompanha essa janela;
    -- quando ela fica velha, a leitura completa começa de novo com outra janela.
    window_start              timestamptz,
    window_end                timestamptz,
    -- Pedido de leitura (webhook do Graph ou o botão "Sincronizar agora").
    sync_requested_at         timestamptz,
    last_synced_at            timestamptz,
    last_error                text        NOT NULL DEFAULT '',
    -- Assinatura de webhook do Graph em /me/events. client_state é o segredo
    -- que o Graph devolve em cada notificação.
    subscription_id           text        UNIQUE,
    subscription_client_state text,
    subscription_expires_at   timestamptz,
    created_at                timestamptz NOT NULL DEFAULT now(),
    updated_at                timestamptz NOT NULL DEFAULT now()
);
CREATE TRIGGER outlook_calendars_updated_at BEFORE UPDATE ON outlook_calendars
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Reuniões do calendário que viram sugestões de lançamento.
CREATE TABLE calendar_suggestions (
    id              uuid        PRIMARY KEY DEFAULT uuid_generate_v7(),
    organization_id uuid        NOT NULL REFERENCES organizations (id),
    user_id         uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    source          text        NOT NULL DEFAULT 'outlook' CHECK (source IN ('outlook')),
    -- Id do evento no Graph.
    external_id     text        NOT NULL,
    subject         text        NOT NULL DEFAULT '',
    starts_at       timestamptz NOT NULL,
    ends_at         timestamptz NOT NULL,
    location        text        NOT NULL DEFAULT '',
    organizer       text        NOT NULL DEFAULT '',
    web_link        text        NOT NULL DEFAULT '',
    -- open: aparece no calendário. accepted: virou lançamento. dismissed: a
    -- pessoa ignorou. Mudanças da reunião no Outlook não reabrem a sugestão.
    status          text        NOT NULL DEFAULT 'open'
                                CHECK (status IN ('open', 'accepted', 'dismissed')),
    time_entry_id   uuid        REFERENCES time_entries (id) ON DELETE SET NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CHECK (ends_at > starts_at),
    UNIQUE (user_id, source, external_id)
);
CREATE INDEX calendar_suggestions_user_starts_idx ON calendar_suggestions (user_id, starts_at);
CREATE TRIGGER calendar_suggestions_updated_at BEFORE UPDATE ON calendar_suggestions
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- +goose Down
DROP TABLE calendar_suggestions;
DROP TABLE outlook_calendars;
DELETE FROM integration_connections WHERE provider = 'outlook';
ALTER TABLE integration_connections DROP CONSTRAINT integration_connections_provider_check;
ALTER TABLE integration_connections ADD CONSTRAINT integration_connections_provider_check
    CHECK (provider IN ('jira'));
