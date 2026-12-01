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
| `docker-compose.yml` | Postgres 16 para desenvolvimento |

## Pré-requisitos

- Go 1.24+
- Node 22+ e pnpm 10 (`corepack enable`)
- Docker com Compose v2

## Começando

```bash
cp .env.example .env   # opcional; os padrões já servem para desenvolvimento
make setup             # instala dependências de Node e Go
make dev               # sobe Postgres, API, worker e web
```

Depois abra http://localhost:5173. A página mostra o estado da API e do banco.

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
| `make dev` | Sobe tudo. `Ctrl+C` para a API, o worker e o web |
| `make dev-api`, `make dev-worker`, `make dev-web` | Sobe uma parte só |
| `make db-up`, `make db-down`, `make db-reset`, `make psql` | Gerencia o Postgres local |
| `make generate` | Regera Go e TypeScript a partir de `api/openapi.yaml` |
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
| `API_URL` | `http://localhost:8080` | Destino do proxy do Vite |

Fora de `development` os logs saem em JSON, o health check não mostra detalhes
de erro e a senha de desenvolvimento do banco é recusada.

## Próximos módulos

O plano completo está dividido em módulos (M01 a M18). Este repositório nasceu
com o M01 (fundação). Os próximos são o M02 (migrações, sqlc e fila River) e o
M03 (imagens Docker, homologação e monitoração).
