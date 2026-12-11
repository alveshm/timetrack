# Sugestões do Outlook (M14)

As reuniões da agenda do Outlook de cada pessoa aparecem no calendário de
lançamentos como **blocos tracejados**. Um clique abre o formulário de
lançamento já com o horário e o assunto da reunião: a pessoa escolhe a issue
do Jira, ajusta o horário se a reunião não durou o previsto e salva. Ou
clica em "Ignorar reunião" e ela some.

Uma reunião marcada agora aparece no calendário em cerca de um minuto (com o
webhook do Graph) ou em até `OUTLOOK_SYNC_INTERVAL` mais um minuto (sem ele).

## Conectar a conta Microsoft

O login padrão é com e-mail e senha, então a agenda é conectada **à parte**,
como o Jira: no cartão **Agenda do Outlook** da tela inicial, "Conectar o
Outlook" leva à tela de consentimento da Microsoft. Quem entra com a conta
Microsoft também passa por esse consentimento uma vez, porque o login só pede
o perfil, não a agenda.

1. `GET /api/v1/integrations/outlook/connect?return_to=/...` grava o pedido
   (`oauth_requests`, ligado à pessoa da sessão, 10 minutos) e redireciona para
   `login.microsoftonline.com/<tenant>/oauth2/v2.0/authorize` com os escopos
   `offline_access User.Read Calendars.Read` (só leitura da agenda).
2. A Microsoft volta em `GET /api/v1/integrations/outlook/callback`. A API
   confere o state, troca o código pelos tokens e lê a conta no Graph (`/me`).
3. Numa transação: guarda os tokens **cifrados** em `integration_connections`
   (provider `outlook`, mesma chave `TOKEN_ENCRYPTION_KEY` do Jira), cria a
   linha de `outlook_calendars` pedindo a primeira leitura e registra
   `connect` no `audit_log`.
4. Volta para `return_to?outlook=connected`, ou `?outlook_error=<código>`:
   `denied`, `state`, `provider`, `not_configured`, `internal`.

A conta Microsoft conectada não precisa ser a mesma do login (nem o e-mail).

"Sincronizar agora" (`POST /api/v1/integrations/outlook/sync`) pede uma leitura
ao worker. "Desconectar" (`DELETE /api/v1/integrations/outlook`) cancela a
assinatura do webhook, apaga os tokens e as sugestões; os lançamentos criados a
partir delas ficam.

Os tokens seguem as mesmas regras do Jira ([jira.md](jira.md#tokens)): renovados
2 minutos antes de vencer, com a linha travada porque a Microsoft gira o refresh
token. Se a Microsoft recusa a renovação (`invalid_grant`, `interaction_required`:
senha trocada, acesso revogado, política de acesso condicional), a conexão vira
`needs_reauth` e o cartão pede para conectar de novo.

## Como as reuniões chegam

```
Outlook ──(webhook)──▶ API: POST /api/v1/webhooks/msgraph
                          └─ marca outlook_calendars.sync_requested_at
worker: dispatch_outlook_syncs (a cada 15 s)
          └─ enfileira outlook_sync_calendar (um por pessoa por vez)
worker: outlook_sync_calendar
          └─ GET /me/calendarView/delta  →  calendar_suggestions
calendário: GET /api/v1/calendar-suggestions (a cada 60 s e ao voltar à aba)
```

- **Delta:** a primeira leitura é completa, numa janela de `OUTLOOK_PAST_DAYS`
  dias atrás até `OUTLOOK_FUTURE_DAYS` à frente, e guarda o `@odata.deltaLink`.
  As seguintes só trazem o que mudou. Quando a janela envelhece uma semana, ou
  o Graph esquece o delta (`410 SyncStateNotFound`), a leitura volta a ser
  completa e apaga as sugestões de reuniões que não existem mais.
- **Webhook:** depois de cada leitura o worker cria (ou renova, quando falta
  menos de 1 dia) uma assinatura do Graph em `me/events`, válida por quase 3
  dias, com um `clientState` aleatório por pessoa. A rota do webhook é
  **pública** (o Graph não tem sessão): ela responde o `validationToken` na
  criação da assinatura e, nas notificações, só aceita as que trazem o
  `clientState` certo. Ela não chama o Graph: só marca a leitura como pedida e
  responde 202. Notificações de ciclo de vida (`reauthorizationRequired`,
  `subscriptionRemoved`) fazem a próxima leitura renovar ou recriar a assinatura.
- **Leitura periódica:** além dos pedidos, cada agenda é lida a cada
  `OUTLOOK_SYNC_INTERVAL` (padrão 5 minutos), o que cobre notificações perdidas
  e ambientes sem webhook.

### Que eventos viram sugestão

Reuniões com horário que ocupam a agenda. Ficam de fora: eventos de dia inteiro
(feriados, férias), cancelados, recusados pela pessoa e marcados como "livre".
Se uma reunião muda de horário, a sugestão acompanha; se é apagada, cancelada
ou recusada, a sugestão some.

Uma sugestão **ignorada** não volta, mesmo que a reunião mude. Uma sugestão
**aceita** fica ligada ao lançamento (`time_entry_id`) e não aparece mais. O
calendário também esconde a reunião que já tem lançamento cobrindo pelo menos
metade dela (a pessoa lançou à mão).

## API

| Rota | O que faz |
| --- | --- |
| `GET /integrations/outlook` | Estado: `not_configured`, `not_connected`, `connected`, `needs_reauth`, última leitura, se o webhook está valendo |
| `POST /integrations/outlook/sync` | Pede uma leitura agora (202) |
| `DELETE /integrations/outlook` | Desconecta |
| `GET /calendar-suggestions?from=&to=` | Sugestões abertas da pessoa no intervalo (até 62 dias) |
| `POST /calendar-suggestions/{id}/accept` | Liga a sugestão ao lançamento criado (`{"timeEntryId": ...}`) |
| `POST /calendar-suggestions/{id}/dismiss` | Ignora a sugestão |

Fora do contrato: `GET /integrations/outlook/connect`, `GET
/integrations/outlook/callback` (navegação) e `POST /webhooks/msgraph` (Graph).

## Configuração

| Variável | Padrão | O que é |
| --- | --- | --- |
| `OUTLOOK_CLIENT_ID`, `OUTLOOK_CLIENT_SECRET` | as `ENTRA_*` | Registro de app no Entra ID. Vazias, usa o mesmo do login Microsoft |
| `OUTLOOK_TENANT_ID` | `ENTRA_TENANT_ID`, ou `organizations` | Tenant aceito |
| `TOKEN_ENCRYPTION_KEY` | (obrigatória) | Cifra os tokens. Só com as `ENTRA_*` e sem chave, o Outlook fica desligado |
| `OUTLOOK_WEBHOOK_URL` | `PUBLIC_URL/api/v1/webhooks/msgraph` se https | Endereço do webhook. `off` desliga; em http fica desligado |
| `OUTLOOK_SYNC_INTERVAL` | `5m` | Leitura periódica de cada agenda (mínimo `1m`) |
| `OUTLOOK_PAST_DAYS`, `OUTLOOK_FUTURE_DAYS` | `14`, `28` | Janela lida |
| `OUTLOOK_ENABLED` | `true` | `false` desliga mesmo com as `ENTRA_*` |
| `GRAPH_API_URL`, `OUTLOOK_AUTHORITY` | Graph v1.0 e `login.microsoftonline.com` | Para nuvens soberanas ou testes |

A API e o **worker** leem essas variáveis: o worker lê as agendas e assina o
webhook, então precisa também de `PUBLIC_URL`.

### Registro de app

Use o registro do login Microsoft ([login.md](login.md#registrar-o-app-no-entra-id))
ou crie outro. Nele:

1. **Authentication > Web > Redirect URIs:** acrescente
   `<PUBLIC_URL>/api/v1/integrations/outlook/callback`.
2. **API permissions > Microsoft Graph > Delegated:** `Calendars.Read`,
   `User.Read` e `offline_access`. Se o tenant não deixa as pessoas
   consentirem sozinhas, um administrador clica em "Grant admin consent".
3. O webhook só funciona com `PUBLIC_URL` em https e acessível pela internet.
   Em desenvolvimento (`http://localhost`) as reuniões chegam pela leitura
   periódica; para testar o webhook, use um túnel https e
   `OUTLOOK_WEBHOOK_URL=https://<túnel>/api/v1/webhooks/msgraph`.

Em homologação (Azure) as sugestões ligam sozinhas quando o login Microsoft e
`TOKEN_ENCRYPTION_KEY` estão configurados; o parâmetro `outlookEnabled=false`
do Bicep desliga.

## Testes

`internal/outlook` testa contra uma Microsoft falsa (`fakegraph_test.go`:
token endpoint com refresh rotativo, `/me`, delta paginado com `@removed` e
410, assinaturas). `worker_test.go` roda o worker de verdade: a reunião nova
chega ao calendário pelo webhook em segundos. Os testes da API
(`internal/api/outlook_test.go`) cobrem as rotas de sugestões e conferem as
respostas contra o contrato.
