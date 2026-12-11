# Integração com o Jira Cloud

Cada pessoa conecta a própria conta Atlassian (OAuth 2.0 "3LO", autorização
de três pontas). Tudo o que o sistema faz no Jira sai em nome dela, com as
permissões que ela já tem lá: quem não enxerga um projeto no Jira também não
o enxerga aqui.

Este módulo (M05) entrega a conexão, a guarda dos tokens e o cliente Go. O
seletor de issues (M08), a criação de issue (M12) e o envio de worklogs (M13)
usam o cliente daqui.

## Como funciona

1. Na tela inicial, o cartão **Jira** mostra o estado (`GET
   /api/v1/integrations/jira`). "Conectar o Jira" abre `GET
   /api/v1/integrations/jira/connect?return_to=/...`.
2. A API grava um pedido (`oauth_requests`: state ligado à pessoa da sessão,
   válido por 10 minutos) e redireciona para `auth.atlassian.com/authorize`
   com `audience=api.atlassian.com`, `prompt=consent` e os escopos
   `read:jira-work write:jira-work read:jira-user offline_access`.
3. A Atlassian volta em `GET /api/v1/integrations/jira/callback`. A API
   confere que o state existe, não venceu e é **da mesma pessoa** da sessão
   (vale uma vez), troca o código pelos tokens, lista os sites acessíveis
   (`/oauth/token/accessible-resources`) e lê a conta (`/me`).
4. Escolha do site Jira, nesta ordem:
   - o site que a organização já usa (`organizations.jira_cloud_id`, gravado
     na primeira conexão da organização);
   - o de `JIRA_SITE_URL`, se definido;
   - o único site com Jira que a conta enxerga.
5. Numa transação: liga a organização ao site, grava o `accountId` em
   `users.jira_account_id`, guarda os tokens **cifrados** em
   `integration_connections` e registra `connect` no `audit_log`.
6. Volta para `return_to?jira=connected`, ou `?jira_error=<código>` se algo
   falhou: `denied`, `state`, `provider`, `not_configured`, `no_site`,
   `multiple_sites`, `wrong_site`, `site_taken`, `account_taken`, `internal`.
   A tela traduz o código; o detalhe vai para o log da API.

"Testar conexão" (`POST /api/v1/integrations/jira/verify`) renova o token se
preciso e lê `/rest/api/3/myself`. "Desconectar" (`DELETE
/api/v1/integrations/jira`) apaga os tokens e registra `disconnect`. A Atlassian
não tem revogação pela API: o app continua listado em
[Perfil > Apps conectados](https://id.atlassian.com/manage-profile/apps) até a
pessoa removê-lo lá. O `users.jira_account_id` fica, para os worklogs já
enviados continuarem ligados à pessoa.

## Tokens

- **Cifrados** com AES-256-GCM (`internal/secretbox`) pela chave
  `TOKEN_ENCRYPTION_KEY`, que fica fora do banco (Key Vault em homologação).
  Cada valor cifrado é amarrado à pessoa: copiado para a linha de outra, não
  abre.
- **Renovados** quando faltam menos de 2 minutos para vencer (o access token da
  Atlassian vale 1 hora). A Atlassian **gira o refresh token** (o antigo deixa
  de valer), então a renovação trava a linha (`SELECT ... FOR UPDATE`) e as
  requisições que chegam juntas reaproveitam o token novo em vez de renovar de
  novo.
- Se a Atlassian recusa a renovação (`invalid_grant`: a pessoa removeu o app ou
  ficou 90 dias sem uso), a conexão vira `needs_reauth` e a tela pede para
  conectar de novo.
- **Rotação da chave:** gere uma nova, ponha a atual em
  `TOKEN_ENCRYPTION_KEY_OLD` e a nova em `TOKEN_ENCRYPTION_KEY`. Os tokens
  antigos continuam abrindo e são regravados com a nova chave no próximo
  refresh (em até 1 hora de uso). Perder a chave só obriga todo mundo a
  conectar de novo.

## Cliente Go

```go
c, err := jiraSvc.Client(ctx, principal.UserID) // ErrNotConnected, ErrNeedsReauth, ErrNotConfigured
var out T
err = c.Do(ctx, http.MethodGet, "/rest/api/3/issue/PROJ-1", nil, nil, &out)
```

- Chama `https://api.atlassian.com/ex/jira/{cloudId}` com o token da pessoa.
- **Limite de taxa** por pessoa (`JIRA_RATE_LIMIT` chamadas/s, rajada
  `JIRA_RATE_BURST`), para não estourar o limite da Atlassian.
- **429 e 503**: espera o `Retry-After` (até 30 s) ou 1 s, 2 s, 4 s, e tenta até
  4 vezes.
- **401**: renova o token uma vez e repete; se o Jira recusar de novo, marca
  `needs_reauth`.
- Erros do Jira voltam como `*jira.APIError` (status e mensagens);
  `jira.IsNotFound(err)` identifica 404.

Os módulos seguintes acrescentam métodos ao `Client` (busca de issues, criar
issue, worklogs) em vez de montar requisições à mão.

## Seletor de issues (M08)

`GET /api/v1/jira/issues/picker?q=&limit=` alimenta o componente
`IssuePicker` (`apps/web/src/issues`), que o formulário de bloco do calendário
(M11) usa para escolher a issue: ele abre focado ao desenhar um bloco no
calendário (ver [calendario.md](calendario.md)).

| `q` | O que volta |
| --- | --- |
| vazio | `recent`: issues em que a pessoa lançou horas aqui (a mais recente primeiro), completadas com as últimas que ela abriu no Jira (`issueHistory()`); `assigned`: abertas atribuídas a ela, sem repetir as recentes |
| `PROJ-123` (qualquer caixa) | `results` com essa issue, ou vazio |
| link do site (`/browse/PROJ-123` ou `?selectedIssue=PROJ-123`) | `results` com essa issue; link de outro site dá 422 `jira_other_site` |
| outro texto | `results` com as issues cujo título tem todas as palavras (cada uma como prefixo) |

- Tudo sai do Jira com o token da pessoa: ela só acha o que o Jira deixa ela
  ver. As sugestões sem texto saem em duas buscas em paralelo.
- O texto livre vira `summary ~ "palavra*"` só com letras e números, em
  minúsculas, então aspas e operadores digitados não mudam a JQL.
- Toda issue devolvida vai para a cópia local `jira_issues` da organização (uma
  versão mais antiga não sobrescreve uma mais nova). A API de lançamentos
  aponta para a issue pela cópia.
- Junto com cada issue vai para a cópia a issue-pai e, nas subtarefas, também
  a avó (o épico), para os relatórios (M10) mostrarem o épico com título. Só
  busca o que falta na cópia (até 20 por chamada, 4 ao mesmo tempo); pai que a
  pessoa não vê no Jira fica de fora, e falhas só vão para o log.
- A cópia é da organização, mas o seletor nunca busca nela por texto: as
  recentes vêm só dos lançamentos da própria pessoa, e a busca vai sempre ao
  Jira. Assim ninguém acha pelo sistema uma issue que o Jira esconde dela.
- `jiraSvc.LookupIssue(ctx, principal, "PROJ-1")` busca uma chave no Jira e
  grava a cópia; serve para quem recebe uma chave fora do seletor. Ele usa
  conexões do pool, então não pode rodar dentro do `IssueResolver` da API de
  lançamentos (que recebe a transação aberta): para aceitar chaves digitadas à
  mão, os lançamentos precisam resolver a chave antes de abrir a transação.
- Erros: 409 `jira_not_configured`, `jira_not_connected` ou `jira_needs_reauth`
  (a tela oferece conectar), 422 `jira_other_site` ou `jira_link_unknown`, 502
  `jira_unavailable`.
- No navegador a busca espera 250 ms depois da última tecla, e as respostas
  ficam 30 s em cache por texto.

## Criar issue pelo sistema (M12)

Quando a busca do seletor não acha a issue, a última opção da lista é
**+ Criar issue “texto digitado”** (também numa busca que achou algo; só não
aparece para link colado). Ela abre um formulário curto (`CreateIssueForm`):
projeto, tipo, resumo (já com o texto buscado), descrição opcional, "Atribuir a
mim" e "Iniciar o timer nela", os dois marcados. A issue criada já fica
escolhida no seletor.

- `GET /api/v1/jira/projects?q=` lista os projetos onde a pessoa pode criar
  issues (`/rest/api/3/project/search?action=create&expand=issueTypes`, até 50
  por nome; `q` filtra), sem os tipos de subtarefa. O navegador lembra o último
  projeto usado (`localStorage`) e escolhe Tarefa (ou Task) como tipo padrão.
- `POST /api/v1/jira/issues` com `projectKey`, `issueTypeId`, `summary` (uma
  linha, até 255), `description` (texto; cada linha vira um parágrafo em ADF),
  `assignToMe` (padrão true) e `startTimer` (padrão false; a tela manda true).
  Responde 201 com a issue, `assigned` e, com `startTimer`, o estado do timer.
- Antes de criar, lê os campos da tela de criação
  (`/rest/api/3/issue/createmeta/{projeto}/issuetypes/{tipo}`). Campo
  obrigatório sem valor padrão que o formulário não tem (campo customizado)
  bloqueia: nada é criado e o 422 `jira_required_fields` traz os nomes e
  `createUrl`, que abre a criação no próprio Jira com projeto, tipo e resumo
  preenchidos. Descrição e responsável só vão no corpo se estiverem na tela.
- Tudo vai com o token da pessoa (o escopo `write:jira-work` já cobre): ela
  fica como relatora e o Jira aplica as permissões dela. Com o responsável fora
  da tela, a atribuição sai numa segunda chamada
  (`PUT /issue/{chave}/assignee`); se o Jira recusar, a issue fica criada sem
  dono e `assigned` volta false (a tela avisa).
- A issue criada vai para a cópia local `jira_issues`. O play roda depois da
  criação, numa transação própria: se falhar (por exemplo, `overlap` com um
  bloco que vai até mais tarde), a issue continua criada e a resposta traz
  `timerError`.
- Erros: 400 `invalid_request`, 409 `jira_not_configured`/`jira_not_connected`/
  `jira_needs_reauth`, 422 `jira_project_unknown`, `jira_required_fields` ou
  `jira_rejected` (com `jiraMessages`, as mensagens do Jira), 502
  `jira_unavailable`.
- Sem migração. Ainda não há valores padrão por projeto definidos pelo admin
  (o plano sugere isso para projetos com campos customizados obrigatórios).

## Envio de worklogs (M13)

Cada bloco fechado numa issue vira um worklog na issue, criado com a conta
Atlassian de quem lançou (as permissões do Jira valem como valem para ela). O
sistema de horas é a fonte da verdade: o Jira recebe cópias.

1. **Caixa de saída no banco.** O gatilho `time_entries_mark_worklog_pending`
   (migração 00016) marca o bloco como `pending` em `external_links` na mesma
   transação que grava a mudança, venha ela da API, do timer, de um job ou de
   qualquer rota nova. Só contam issue, início, fim, descrição e exclusão:
   mudar o status (aprovação) não reenvia. Trecho aberto do timer não vai;
   ele entra quando fecha. Bloco de atividade interna só entra se já teve
   worklog (trocou de issue para atividade), para o worklog sair do Jira.
2. **Despachante.** O job periódico `dispatch_worklogs` (a cada 10 s) enfileira
   um `jira_sync_entry` por bloco pendente. A fila aceita um job por bloco por
   vez, então mudanças seguidas não criam dois worklogs.
3. **Envio.** `jira.Service.SyncEntry` cria (`POST /issue/{id}/worklog`),
   altera (`PUT .../worklog/{id}`), move de issue (apaga e cria) ou apaga
   (`DELETE`) o worklog, com `started`, `timeSpentSeconds` (os minutos de
   `duration_min`) e a descrição como comentário. Vai com
   `notifyUsers=false` e `adjustEstimate=auto`.

Garantias:

- **Sem duplicata.** Antes do `POST` a issue fica gravada em
  `external_parent_id`; cada worklog leva a propriedade `timetrack` com o id do
  bloco. Se a resposta do `POST` se perder, a próxima tentativa acha o worklog
  pela propriedade em vez de criar outro.
- **Sem versão velha.** O envio termina com `synced` só se o bloco ainda está
  na versão enviada; se mudou no meio, fica `pending` e sai de novo.
- **Worklog apagado à mão no Jira** é recriado na próxima mudança do bloco ou
  ao reenviar.

Falhas (`external_links.error_code`):

| Código | Quando | O que acontece |
| --- | --- | --- |
| `jira_unavailable` | 5xx, rede, 429 depois das tentativas do cliente | Continua `pending`; a fila tenta 10 vezes com intervalo crescente (umas 7 h) e então `failed` |
| `not_connected`, `needs_reauth` | A pessoa não conectou ou precisa conectar de novo | `failed`; volta sozinho para a fila quando ela conecta |
| `issue_not_found`, `forbidden`, `rejected` | O Jira recusou (404, 403, 400) | `failed` até a pessoa editar o bloco ou reenviar |
| `too_short` | Menos de 1 minuto | `failed` (o Jira não aceita) |
| `not_configured` | Sem `JIRA_CLIENT_ID` | O despachante nem enfileira: os blocos ficam `pending` |

API e tela:

- `TimeEntry.jiraSync` traz `status` (`pending`, `synced`, `failed`),
  `errorCode`, `error` e `syncedAt`. Vazio em blocos sem worklog.
- `POST /time-entries/{id}/jira-sync` reenvia (202). Serve também para refazer
  um worklog apagado no Jira ou tirar do Jira o worklog de um bloco apagado.
- `GET /integrations/jira/worklogs` conta os envios da pessoa e lista os
  parados (até 50).
- Na web, `WorklogSummaryCard` (página inicial) mostra o resumo com
  "Reenviar"; `WorklogSyncBadge` é o selo de cada bloco, para o calendário
  (M11).

O **worker** precisa das mesmas `JIRA_*` e `TOKEN_ENCRYPTION_KEY` da API (o
compose e o Bicep já passam). Sem elas no worker os blocos ficam pendentes.


## Criar o app na Atlassian

Precisa de uma conta Atlassian com acesso ao site Jira da empresa. Nenhum
recurso pago.

1. Abra o [Developer Console](https://developer.atlassian.com/console/myapps/)
   e crie um app **OAuth 2.0 integration**.
2. **Permissions > Jira API > Add**, e em **Configure** marque os escopos
   clássicos `read:jira-work`, `write:jira-work` e `read:jira-user`.
3. **Authorization > OAuth 2.0 (3LO) > Configure**: callback URL
   `<PUBLIC_URL>/api/v1/integrations/jira/callback`. Em desenvolvimento:
   `http://localhost:5173/api/v1/integrations/jira/callback`.
4. **Settings**: copie o Client ID e o Secret.
5. **Distribution**: enquanto o app estiver em desenvolvimento só o dono
   consegue autorizar. Para outras pessoas da empresa conectarem, mude para
   **Sharing** e preencha os dados pedidos.

### Local

No `.env` (o `make up` e o `make dev` leem):

```
JIRA_CLIENT_ID=<client id>
JIRA_CLIENT_SECRET=<secret>
TOKEN_ENCRYPTION_KEY=<saída de: openssl rand -base64 32>
```

### Homologação

| Onde | Nome | Valor |
| --- | --- | --- |
| Variables (do repositório) | `JIRA_CLIENT_ID` | Client ID do app. Vazio deixa o Jira desligado |
| Variables (opcional) | `JIRA_SITE_URL` | Site fixo, se as contas enxergam mais de um |
| Environments > staging > Secrets | `JIRA_CLIENT_SECRET` | Secret do app; vai para o Key Vault como `jira-client-secret` |
| Environments > staging > Secrets | `TOKEN_ENCRYPTION_KEY` | `openssl rand -base64 32`; vai para o Key Vault como `token-encryption-key` |

Depois do deploy, cadastre `<endereço>/api/v1/integrations/jira/callback` no
app da Atlassian.

## Variáveis

| Variável | Padrão | Para quê |
| --- | --- | --- |
| `JIRA_CLIENT_ID` | vazio | Client ID do app OAuth 2.0. Vazio desliga a integração |
| `JIRA_CLIENT_SECRET` | vazio | Secret do app (obrigatório com `JIRA_CLIENT_ID`) |
| `TOKEN_ENCRYPTION_KEY` | vazio | Chave AES de 32 bytes em base64 (obrigatória com `JIRA_CLIENT_ID`) |
| `TOKEN_ENCRYPTION_KEY_OLD` | vazio | Chave anterior, só para decifrar durante a rotação |
| `JIRA_SITE_URL` | vazio | Site Jira fixo, por exemplo `https://empresa.atlassian.net` |
| `JIRA_RATE_LIMIT` | `5` | Chamadas por segundo ao Jira, por pessoa |
| `JIRA_RATE_BURST` | `10` | Chamadas que podem sair de uma vez |
| `JIRA_AUTH_URL` | `https://auth.atlassian.com` | Servidor de autorização (testes) |
| `JIRA_API_URL` | `https://api.atlassian.com` | Gateway da API (testes) |

## Testes

`internal/jira` sobe uma Atlassian falsa (`fakeatlassian_test.go`) com token
endpoint de refresh rotativo, sites, `/me` e `/myself`, e cobre: conectar e
desconectar, isolamento entre pessoas (state de outra pessoa, status e DELETE),
renovação única com requisições simultâneas, 401 com renovação, acesso
revogado (`needs_reauth`), 429 com nova tentativa, limite de taxa, escolha do
site e integração desligada. `fakejira_test.go` acrescenta issues com
permissão por conta, histórico, atribuídas e busca por título; `picker_test.go`
cobre sugestões, chave, link, texto, JQL com texto malicioso, isolamento entre
pessoas e erros do Jira. `fakeworklogs_test.go` acrescenta worklogs (com
propriedades, autor e falhas sob encomenda) e `worklogs_test.go` cobre criar,
editar, trocar de issue, apagar, resposta perdida sem duplicata, worklog
apagado no Jira, falhas permanentes e passageiras, reconexão, bloco alterado
durante o envio e o worker de verdade (fila River) enviando sozinho.
`fakecreate_test.go` imita projetos, tela de criação
(paginada), `POST /issue` e atribuição; `create_test.go` cobre lista de
projetos, criação com descrição e responsável, responsável fora da tela, campo
customizado obrigatório e recusa do Jira. Em `internal/api`,
`jira_create_test.go` cria e dá play (e o caso de `overlap`) contra o contrato.
Nenhum teste fala com a Atlassian de verdade.
