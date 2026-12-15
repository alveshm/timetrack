# API de lançamentos

Rotas em `/api/v1/time-entries` (contrato em `api/openapi.yaml`). Toda rota
enxerga só os lançamentos da pessoa logada; mutações precisam de `X-CSRF-Token`
(ver [login.md](login.md)).

| Rota | Para quê |
| --- | --- |
| `GET /time-entries?from=&to=` | Blocos que tocam `[from, to)`, até 62 dias, com issue ou atividade |
| `GET /time-entries/{id}` | Um bloco, com `ETag` |
| `POST /time-entries` | Cria um bloco numa issue (`jiraIssueKey`) ou atividade (`activityId`) |
| `POST /time-entries/bulk` | Cria até 200 blocos, tudo ou nada (copiar semana, aceitar sugestões) |
| `PATCH /time-entries/{id}` | Muda horário, descrição ou alvo; exige `If-Match` |
| `DELETE /time-entries/{id}` | Exclui (lógico); `If-Match` opcional |

## Regras

- **Sem sobreposição.** Quem garante é o banco (`EXCLUDE` em `time_entries`);
  a API devolve 409 `overlap`. Encostar (um termina 10:00, outro começa 10:00)
  pode. Um timer rodando vale até o infinito: nada pode ser lançado depois do
  início dele.
- **Bloco de até 24 h**, fim depois do início, descrição até 2000 caracteres.
- **Issue precisa estar na cópia local** (`jira_issues`), senão 422
  `jira_issue_unknown`. Quem preenche a cópia é o seletor de issues (M08). Uma
  chave que chega de fora do seletor (digitada à mão, colada num script) é
  buscada no Jira com a conta da pessoa **antes** da transação
  (`Server.prefetchIssues`, em `internal/api/issue_prefetch.go`): vale para
  criar, criar em lote (até 20 chaves novas por pedido), trocar a issue de um
  bloco e dar play no timer. Se o Jira não está configurado, a pessoa não
  conectou ou a issue não existe, a resposta continua 422. O `IssueResolver`
  padrão (`api.CachedIssues`) recebe a transação do lançamento: não pegue outra
  conexão do pool dentro dele.
- **Atividade** precisa ser da organização e estar ativa (422
  `activity_unknown` / `activity_inactive`).
- **Aprovado não muda**: PATCH e DELETE de bloco `approved` dão 409 `locked`.
  Semana enviada para aprovação também trava (criar, mudar ou excluir dá 409
  `locked`), e o período fechado pelo admin dá 409 `period_closed`. Ver
  [aprovacao.md](aprovacao.md).
- **Timer rodando** (`endedAt` vazio) aceita troca de issue, descrição e
  início, mas o fim só muda pelas rotas de timer (ver [timer.md](timer.md)):
  409 `timer_running`.

## Concorrência: `If-Match`

Cada bloco tem `version`, que um gatilho do banco sobe a cada `UPDATE` (inclusive
os feitos pelo timer ou por jobs). A API devolve `ETag: "N"` no GET, na criação
e no PATCH. O PATCH sem `If-Match` dá 428; com versão velha dá 412
`version_mismatch` e o cliente deve recarregar o bloco. Aceita `W/"N"`, lista e `*`.

## Repetição segura: `Idempotency-Key`

`POST /time-entries` e `/bulk` aceitam `Idempotency-Key` (1 a 255 caracteres,
por pessoa). O cliente gera um UUID por tentativa lógica (ao abrir o formulário
ou ao soltar o bloco no calendário) e reusa se precisar repetir:

- mesma chave e mesmo corpo em até 24 h: devolve a resposta da primeira vez;
- mesma chave com outro corpo ou outra rota: 422 `idempotency_key_reused`;
- pedidos simultâneos com a mesma chave esperam um pelo outro (trava consultiva
  no Postgres) e criam um bloco só;
- só sucesso fica guardado, então um pedido que falhou pode ser repetido com a
  mesma chave.

As chaves ficam em `idempotency_keys`; o worker apaga as com mais de 24 h a
cada hora (`cleanup_idempotency_keys`).

## Testes

`backend/internal/api/time_entries_test.go` sobe a API inteira sobre um
Postgres real e confere cada resposta contra o contrato OpenAPI (status
declarado, corpo, cabeçalhos). `TestContractCoverage` falha se alguma resposta
declarada para `/time-entries` não aparecer em nenhum teste.
