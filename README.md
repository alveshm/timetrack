# Timetrack

Sistema de lançamento de horas por calendário, com timer play/pause e integração
com Jira Cloud, Outlook e Microsoft Teams. Cada lançamento aponta para uma issue
do Jira.

Este repositório é um monorepo:

| Pasta | O que é |
| --- | --- |
| `api/openapi.yaml` | Contrato da API. Fonte da verdade para o código gerado |
| `backend/` | Módulo Go com os executáveis `cmd/api`, `cmd/worker` e `cmd/migrate` |
| `backend/internal/api` | Código gerado pelo oapi-codegen e handlers |
| `backend/internal/database/migrations` | Migrações SQL (goose) |
| `backend/internal/db` | Queries SQL e o código Go gerado pelo sqlc |
| `backend/internal/queue` | Fila de jobs (River) e os workers |
| `apps/web` | Frontend React + Vite + TanStack Query |
| `packages/api-client` | Cliente TypeScript tipado gerado do contrato |
| `docker-compose.yml` | Ambiente local: Postgres 16, API, worker e web |
| `docker-compose.prod.yml` | Imagens de produção rodando juntas, para testar antes do deploy |
| `backend/Dockerfile`, `apps/web/Dockerfile` | Imagens de desenvolvimento (`dev`) e de produção (`api`, `worker`, `prod`) |
| `infra/azure` | Homologação no Azure em Bicep |
| `backend/internal/auth` | Login (e-mail e senha, conta Microsoft), sessões e proteção das rotas |
| `docs/deploy.md` | Deploy, monitoração e como ligar a homologação |
| `docs/login.md` | Cadastro, login, sessões, CSRF e como ligar a conta Microsoft |
| `docs/admin.md` | Administração: atividades internas, pessoas e equipes |
| `docs/lancamentos.md` | API de lançamentos: regras, `If-Match` e `Idempotency-Key` |
| `docs/jira.md` | Conexão com o Jira Cloud, tokens e como criar o app na Atlassian |
| `docs/timer.md` | Timer de play e pause: rotas, eventos em tempo real e timer esquecido |
| `docs/calendario.md` | Calendário de lançamentos: semana, dia e lista, arrastar e fuso do perfil |
| `docs/planilha.md` | Planilha de horas em Excel: modelo da pessoa, regras de preenchimento e cálculos |
| `docs/outlook.md` | Sugestões do Outlook: conectar a agenda, delta e webhook do Graph |

## Começando com Docker (recomendado)

Só precisa de Docker com Compose v2 (Docker Desktop, OrbStack ou Docker Engine).
Não é preciso instalar Go nem Node.

```bash
make up      # ou: docker compose up -d --build --wait
```

Depois abra http://localhost:5173 e clique em "Criar conta": o login é com
e-mail e senha, e a primeira pessoa a se cadastrar vira admin. Para ligar
também a conta Microsoft, veja [docs/login.md](docs/login.md). Depois do
login, a página mostra o estado da API e do banco.

Os quatro serviços (Postgres, API, worker e web) rodam em contêineres com o
código montado da sua máquina, então editar um arquivo recarrega sozinho: o Go
recompila pelo [air](https://github.com/air-verse/air) e o Vite faz hot reload.
A primeira subida leva alguns minutos porque baixa os módulos Go e roda o
`pnpm install`; as seguintes usam os volumes de cache e sobem em segundos.

| Comando | O que faz |
| --- | --- |
| `make up` | Sobe tudo e espera ficar saudável |
| `make up-obs` | Igual, mais o Grafana com traces e métricas em http://localhost:3000 |
| `make logs` | Acompanha os logs (`docker compose logs -f api` para um só) |
| `make ps` | Mostra o estado dos contêineres |
| `make down` | Para tudo e mantém os dados |
| `make db-reset` | Apaga só os dados do Postgres |

Se uma porta já estiver em uso, troque no `.env`: `WEB_PORT`, `API_PORT` ou
`POSTGRES_PORT`. Sem `make` (por exemplo no Windows), use os comandos
`docker compose` equivalentes.

## Começando sem Docker para API e web

Para rodar API, worker e web direto na máquina, com só o Postgres no Docker:

- Go 1.24+
- Node 22+ e pnpm 10 (`corepack enable`)
- Docker com Compose v2

```bash
cp .env.example .env   # opcional; os padrões já servem para desenvolvimento
make setup             # instala dependências de Node e Go
make dev               # sobe o Postgres no Docker e API, worker e web localmente
```

Pare o `make up` antes, porque os dois usam as mesmas portas.

| Serviço | Endereço |
| --- | --- |
| Web (Vite) | http://localhost:5173 |
| API | http://localhost:8080/api/v1 |
| Especificação | http://localhost:8080/api/v1/openapi.json |
| Liveness | http://localhost:8080/healthz |
| Postgres | `localhost:5432`, usuário, senha e banco `timetrack` |

O Vite encaminha `/api` para a API, então o navegador fala com uma origem só.

## Comandos

Rode `make help` para a lista completa. Os principais:

| Comando | O que faz |
| --- | --- |
| `make up`, `make down`, `make logs`, `make ps` | Ambiente completo em contêineres |
| `make dev` | Sobe tudo na máquina. `Ctrl+C` para a API, o worker e o web |
| `make dev-api`, `make dev-worker`, `make dev-web` | Sobe uma parte só na máquina |
| `make db-up`, `make db-reset`, `make psql` | Gerencia o Postgres local |
| `make migrate`, `make migrate-status`, `make migration` | Migrações do banco |
| `make generate` | Regera Go (contrato e queries sqlc) e TypeScript |
| `make up-prod`, `make smoke-prod`, `make down-prod` | Imagens de produção na máquina |
| `make lint`, `make test`, `make build` | Qualidade e build |
| `make ci` | Roda o mesmo que o CI |

## Mudando a API

1. Edite `api/openapi.yaml`.
2. Rode `make generate`. Isso atualiza `backend/internal/api/api.gen.go` e
   `packages/api-client/src/schema.gen.ts`.
3. Implemente o método novo em `backend/internal/api/server.go`. O compilador
   avisa enquanto a interface `StrictServerInterface` não estiver completa.
4. Use o cliente tipado no web: `api.GET("/rota")`.

O código gerado fica no Git. O CI falha se ele não bater com o contrato.

## Banco de dados e fila

O schema vive em migrações SQL no formato do [goose](https://pressly.github.io/goose/),
em `backend/internal/database/migrations`, embutidas no binário. As tabelas da
fila [River](https://riverqueue.com) são criadas pela própria biblioteca, numa
trilha de versões separada. O `make up` roda o serviço `migrate` antes da API e
do worker, e os dois recusam subir se faltar alguma migração.

| Comando | O que faz |
| --- | --- |
| `make migration name=adiciona_x` | Cria `000NN_adiciona_x.sql` com as seções Up e Down |
| `make migrate` | Aplica o que falta (num contêiner) |
| `make migrate-down` | Desfaz a última migração do Timetrack |
| `make migrate-status` | Mostra o que já foi aplicado |
| `make dev-migrate` | Aplica as migrações com o Go da máquina |

Para escrever uma query nova:

1. Escreva o SQL em `backend/internal/db/queries/<tabela>.sql`, com o comentário
   `-- name: NomeDaQuery :one|:many|:exec|:execrows`.
2. Rode `make generate`. O [sqlc](https://docs.sqlc.dev) gera o método em
   `backend/internal/db` e lê o schema direto das migrações. A primeira execução
   compila o sqlc, que precisa de um compilador C (gcc ou clang).
3. Use `db.New(pool).NomeDaQuery(ctx, ...)`.

Regras que o banco garante sozinho: cada lançamento aponta para exatamente uma
issue do Jira ou uma atividade interna; blocos da mesma pessoa não se sobrepõem
(um timer aberto conta até ser parado); há no máximo um timer aberto por pessoa;
exclusão é lógica (`deleted_at`). As chaves são UUID v7.

Para enfileirar um job, defina os argumentos e o worker em `backend/internal/queue`
e registre o worker em `registerWorkers`. A API enfileira com `queue.NewInsertClient`,
de preferência na mesma transação que grava os dados (`InsertTx`).

### Testes com banco

Os testes de `internal/database`, `internal/db` e `internal/queue` usam um
Postgres de verdade. Por padrão o pacote `internal/testdb` sobe um contêiner
`postgres:16-alpine` com [Testcontainers](https://golang.testcontainers.org), e
cada teste ganha um banco próprio já migrado. Para usar um Postgres que já está
rodando, aponte `TEST_DATABASE_URL` para ele (o usuário precisa poder criar bancos):

```bash
make db-up
TEST_DATABASE_URL=postgres://timetrack:timetrack@localhost:5432/postgres?sslmode=disable make test-go
```

Sem Docker e sem `TEST_DATABASE_URL`, esses testes são pulados na máquina e
falham no CI.

## Configuração

Tudo vem de variáveis de ambiente (veja `.env.example`):

| Variável | Padrão | Uso |
| --- | --- | --- |
| `APP_ENV` | `development` | `development`, `staging` ou `production` |
| `HTTP_ADDR` | `:8080` | Endereço da API |
| `DATABASE_URL` | Postgres local | Conexão do banco |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `SHUTDOWN_TIMEOUT` | `15s` | Espera para encerrar com segurança |
| `WORKER_TICK` | `30s` | Intervalo do job periódico de heartbeat do worker |
| `TIMER_FORGOTTEN_AFTER` | `4h` | Depois de quanto tempo rodando o worker avisa que o timer pode ter sido esquecido |
| `HEALTH_ADDR` | vazio | Onde o worker responde `/healthz` (`:8081` na imagem) |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | vazio | Destino de traces e métricas; vazio não exporta |
| `API_URL` | `http://localhost:8080` | Destino do proxy do Vite |
| `PUBLIC_URL`, `SIGNUP_*`, `PASSWORD_LOGIN`, `ENTRA_*`, `SESSION_*` | ver [docs/login.md](docs/login.md#variáveis) | Login e sessões (só a API) |
| `OUTLOOK_*` | ver [docs/outlook.md](docs/outlook.md#configuração) | Sugestões do Outlook (API e worker) |
| `docs/jira.md` | Conexão com o Jira Cloud, tokens e como criar o app na Atlassian |

Fora de `development` os logs saem em JSON, o health check não mostra detalhes
de erro e a senha de desenvolvimento do banco é recusada. Logs feitos durante
uma requisição levam `trace_id` e `span_id`.

## Deploy e monitoração

Cada merge na `main` publica em homologação pelo workflow **Deploy homologação**,
depois que o Azure for configurado uma vez. O passo a passo, os custos e onde
ver logs, traces e alertas estão em [docs/deploy.md](docs/deploy.md).

## Próximos módulos

O plano completo está dividido em módulos (M01 a M18). Já estão aqui o M01
(fundação), o M02 (migrações, sqlc e fila River), o M03 (imagens,
homologação e monitoração) e o M04 (login com e-mail e senha ou conta
Microsoft, e sessões). Com o M04
ficam liberados o M05 (conexão com o Jira), o M06 (API de lançamentos) e o
M07 (atividades e admin).
