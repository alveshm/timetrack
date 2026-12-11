-- Sugestões do Outlook (M14).

-- name: UpsertOutlookCalendar :exec
-- Cria (ou reinicia, numa reconexão) o estado da leitura do calendário e já
-- pede a primeira leitura completa.
INSERT INTO outlook_calendars (user_id, connection_id, sync_requested_at)
VALUES (@user_id, @connection_id, now())
ON CONFLICT (user_id) DO UPDATE SET
    connection_id     = EXCLUDED.connection_id,
    delta_link        = NULL,
    window_start      = NULL,
    window_end        = NULL,
    sync_requested_at = now(),
    last_error        = '';

-- name: GetOutlookCalendar :one
SELECT * FROM outlook_calendars WHERE user_id = @user_id;

-- name: RequestOutlookSync :execrows
UPDATE outlook_calendars SET sync_requested_at = now() WHERE user_id = @user_id;

-- name: ListOutlookCalendarsToSync :many
-- Quem tem leitura pedida (webhook, botão, conexão nova) ou leu pela última vez
-- antes de @stale_before, com a conexão ativa.
SELECT oc.user_id
FROM outlook_calendars oc
JOIN integration_connections ic ON ic.id = oc.connection_id
WHERE ic.status = 'active'
  AND (oc.last_synced_at IS NULL
       OR oc.sync_requested_at > oc.last_synced_at
       OR oc.last_synced_at < @stale_before::timestamptz)
ORDER BY oc.sync_requested_at DESC NULLS LAST
LIMIT @max_rows;

-- name: SaveOutlookSyncResult :exec
UPDATE outlook_calendars
SET delta_link     = @delta_link,
    window_start   = @window_start,
    window_end     = @window_end,
    last_synced_at = @synced_at,
    last_error     = ''
WHERE user_id = @user_id;

-- name: SaveOutlookSyncError :exec
-- Grava o erro e conta a tentativa como leitura, para não repetir a cada
-- varredura; a próxima vem depois do intervalo normal ou de outro pedido.
UPDATE outlook_calendars
SET last_error     = @last_error,
    last_synced_at = @synced_at
WHERE user_id = @user_id;

-- name: ResetOutlookDelta :exec
UPDATE outlook_calendars
SET delta_link = NULL, window_start = NULL, window_end = NULL
WHERE user_id = @user_id;

-- name: SaveOutlookSubscription :exec
UPDATE outlook_calendars
SET subscription_id           = @subscription_id,
    subscription_client_state = @subscription_client_state,
    subscription_expires_at   = @subscription_expires_at
WHERE user_id = @user_id;

-- name: GetOutlookCalendarBySubscription :one
SELECT * FROM outlook_calendars WHERE subscription_id = @subscription_id;

-- name: RequestOutlookSyncBySubscription :exec
-- Notificação do webhook. renew = true quando o Graph avisou que a assinatura
-- precisa ser renovada ou caiu: a próxima leitura cria ou renova.
UPDATE outlook_calendars
SET sync_requested_at       = now(),
    subscription_expires_at = CASE WHEN @renew::bool THEN now() ELSE subscription_expires_at END
WHERE subscription_id = @subscription_id;

-- name: UpsertCalendarSuggestion :exec
-- Grava a reunião. Uma sugestão aceita ou ignorada continua assim mesmo se a
-- reunião mudar de horário.
INSERT INTO calendar_suggestions (
    organization_id, user_id, source, external_id, subject,
    starts_at, ends_at, location, organizer, web_link
) VALUES (
    @organization_id, @user_id, 'outlook', @external_id, @subject,
    @starts_at, @ends_at, @location, @organizer, @web_link
)
ON CONFLICT (user_id, source, external_id) DO UPDATE SET
    subject   = EXCLUDED.subject,
    starts_at = EXCLUDED.starts_at,
    ends_at   = EXCLUDED.ends_at,
    location  = EXCLUDED.location,
    organizer = EXCLUDED.organizer,
    web_link  = EXCLUDED.web_link
WHERE (calendar_suggestions.subject, calendar_suggestions.starts_at, calendar_suggestions.ends_at,
       calendar_suggestions.location, calendar_suggestions.organizer, calendar_suggestions.web_link)
   IS DISTINCT FROM
      (EXCLUDED.subject, EXCLUDED.starts_at, EXCLUDED.ends_at,
       EXCLUDED.location, EXCLUDED.organizer, EXCLUDED.web_link);

-- name: DeleteCalendarSuggestion :exec
-- A reunião foi apagada, cancelada ou recusada.
DELETE FROM calendar_suggestions
WHERE user_id = @user_id AND source = 'outlook' AND external_id = @external_id;

-- name: DeleteCalendarSuggestionsNotIn :execrows
-- Depois de uma leitura completa: some o que o calendário não tem mais. As
-- aceitas ficam (o lançamento já existe e a sugestão não aparece).
DELETE FROM calendar_suggestions
WHERE user_id = @user_id AND source = 'outlook' AND status <> 'accepted'
  AND NOT (external_id = ANY(@keep::text[]));

-- name: DeleteOutlookSuggestions :exec
DELETE FROM calendar_suggestions WHERE user_id = @user_id AND source = 'outlook';

-- name: ListOpenCalendarSuggestions :many
SELECT * FROM calendar_suggestions
WHERE user_id = @user_id AND status = 'open'
  AND starts_at < @range_to AND ends_at > @range_from
ORDER BY starts_at, id;

-- name: SetCalendarSuggestionStatus :one
UPDATE calendar_suggestions
SET status = @status, time_entry_id = @time_entry_id
WHERE id = @id AND user_id = @user_id
RETURNING *;

-- name: TimeEntryBelongsTo :one
SELECT EXISTS (SELECT 1 FROM time_entries WHERE id = @id AND user_id = @user_id);
