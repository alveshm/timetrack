# Timetrack

Sistema de lançamento de horas por calendário, com timer play/pause e integração
com Jira Cloud, Outlook e Microsoft Teams. Cada lançamento aponta para uma issue
do Jira.

Este repositório é um monorepo:

| Pasta | O que é |
| --- | --- |
| `api/openapi.yaml` | Contrato da API. Fonte da verdade para o código gerado |
| `backend/` | Módulo Go com os executáveis `cmd/api` e `cmd/worker` |
| `backend/internal/api` | Código gerado pelo oapi-codegen e handlers |
| `apps/web` | Frontend React + Vite + TanStack Query |
| `packages/api-client` | Cliente TypeScript tipado gerado do contrato |
| `docker-compose.yml` | Ambiente local: Postgres 16, API, worker e web |
| `docker-compose.prod.yml` | Imagens de produção rodando juntas, para testar antes do deploy |
| `backend/Dockerfile`, `apps/web/Dockerfile` | Imagens de desenvolvimento (`dev`) e de produção (`api`, `worker`, `prod`) |
| `infra/azure` | Homologação no Azure em Bicep |
| `docs/deploy.md` | Deploy, monitoração e como ligar a homologação |

## Começando com Docker (recomendado)

Só precisa de Docker com Compose v2 (Docker Desktop, OrbStack ou Docker Engine).
Não é preciso instalar Go nem Node.

```bash
make up      # ou: docker compose up -d --build --wait
```

Depois abra http://localhost:5173. A página mostra o estado da API e do banco.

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
| `make generate` | Regera Go e TypeScript a partir de `api/openapi.yaml` |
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

## Configuração

Tudo vem de variáveis de ambiente (veja `.env.example`):

| Variável | Padrão | Uso |
| --- | --- | --- |
| `APP_ENV` | `development` | `development`, `staging` ou `production` |
| `HTTP_ADDR` | `:8080` | Endereço da API |
| `DATABASE_URL` | Postgres local | Conexão do banco |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `SHUTDOWN_TIMEOUT` | `15s` | Espera para encerrar com segurança |
| `WORKER_TICK` | `30s` | Intervalo do laço do worker |
| `HEALTH_ADDR` | vazio | Onde o worker responde `/healthz` (`:8081` na imagem) |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | vazio | Destino de traces e métricas; vazio não exporta |
| `API_URL` | `http://localhost:8080` | Destino do proxy do Vite |

Fora de `development` os logs saem em JSON, o health check não mostra detalhes
de erro e a senha de desenvolvimento do banco é recusada. Logs feitos durante
uma requisição levam `trace_id` e `span_id`.

## Deploy e monitoração

Cada merge na `main` publica em homologação pelo workflow **Deploy homologação**,
depois que o Azure for configurado uma vez. O passo a passo, os custos e onde
ver logs, traces e alertas estão em [docs/deploy.md](docs/deploy.md).

## Próximos módulos

O plano completo está dividido em módulos (M01 a M18). Este repositório nasceu
com o M01 (fundação) e o M03 (imagens, homologação e monitoração). O próximo
no caminho crítico é o M02 (migrações, sqlc e fila River).
