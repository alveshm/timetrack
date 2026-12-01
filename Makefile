# Timetrack: comandos do dia a dia. Rode `make help` para a lista.

SHELL := /bin/bash
.DEFAULT_GOAL := help

-include .env
export

BACKEND   := backend
VERSION   ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT    ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
LDFLAGS   := -s -w \
	-X github.com/alveshm/timetrack/backend/internal/buildinfo.Version=$(VERSION) \
	-X github.com/alveshm/timetrack/backend/internal/buildinfo.Commit=$(COMMIT)
COMPOSE   := docker compose

.PHONY: help
help: ## Lista os comandos
	@awk 'BEGIN {FS = ":.*##"} /^[a-zA-Z_-]+:.*##/ {printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

## ---------- Setup ----------

.PHONY: setup
setup: ## Instala as dependências de Node e Go
	pnpm install --frozen-lockfile
	cd $(BACKEND) && go mod download

## ---------- Desenvolvimento ----------

.PHONY: dev
dev: db-up dev-migrate ## Sobe Postgres, aplica as migrações e roda API (:8080), worker e web (:5173)
	@$(MAKE) --no-print-directory -j3 dev-api dev-worker dev-web

.PHONY: dev-migrate
dev-migrate: ## Aplica as migrações com o Go da máquina
	cd $(BACKEND) && go run ./cmd/migrate up

.PHONY: dev-api
dev-api: ## Roda só a API
	cd $(BACKEND) && go run -ldflags "$(LDFLAGS)" ./cmd/api

.PHONY: dev-worker
dev-worker: ## Roda só o worker
	cd $(BACKEND) && go run -ldflags "$(LDFLAGS)" ./cmd/worker

.PHONY: dev-web
dev-web: ## Roda só o frontend (Vite)
	pnpm --filter @timetrack/web dev

## ---------- Docker (só precisa de Docker instalado) ----------

.PHONY: up
up: ## Sobe tudo em contêineres com hot reload (web :5173, API :8080)
	$(COMPOSE) up -d --build --wait
	@echo ""
	@echo "  Web: http://localhost:$${WEB_PORT:-5173}"
	@echo "  API: http://localhost:$${API_PORT:-8080}/api/v1/health"
	@echo "  Logs: make logs   ·   Parar: make down"

.PHONY: up-obs
up-obs: ## Igual ao up, mais Grafana com traces e métricas (:3000)
	OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-lgtm:4318 $(COMPOSE) --profile observability up -d --build --wait
	@echo ""
	@echo "  Web: http://localhost:$${WEB_PORT:-5173}"
	@echo "  Grafana: http://localhost:$${GRAFANA_PORT:-3000} (Explore > Tempo para traces)"

.PHONY: down
down: ## Para os contêineres (mantém os dados)
	$(COMPOSE) --profile observability down

.PHONY: logs
logs: ## Acompanha os logs dos contêineres
	$(COMPOSE) logs -f --tail=100

.PHONY: ps
ps: ## Mostra o estado dos contêineres
	$(COMPOSE) ps

## ---------- Banco ----------

.PHONY: db-up
db-up: ## Sobe só o Postgres e espera ficar pronto
	$(COMPOSE) up -d --wait postgres

.PHONY: db-down
db-down: ## Para os contêineres (mantém os dados)
	$(COMPOSE) down

.PHONY: db-reset
db-reset: ## Apaga só o volume do Postgres, sobe o banco de novo e aplica as migrações
	$(COMPOSE) rm -s -f postgres
	docker volume rm -f timetrack_postgres-data
	$(COMPOSE) up -d --wait postgres
	$(COMPOSE) run --rm migrate

.PHONY: migrate
migrate: ## Aplica as migrações pendentes (num contêiner, não precisa de Go)
	$(COMPOSE) run --rm migrate

.PHONY: migrate-down
migrate-down: ## Desfaz a última migração do Timetrack
	$(COMPOSE) run --rm migrate go run ./cmd/migrate down

.PHONY: migrate-status
migrate-status: ## Lista as migrações e o que já foi aplicado
	$(COMPOSE) run --rm migrate go run ./cmd/migrate status

.PHONY: migration
migration: ## Cria uma migração nova: make migration name=adiciona_tabela_x
	@test -n "$(name)" || (echo "uso: make migration name=descricao_curta" && exit 1)
	@dir=$(BACKEND)/internal/database/migrations; \
	last=$$(ls $$dir | sed -n 's/^\([0-9]\{5\}\)_.*/\1/p' | sort | tail -1); \
	next=$$(printf '%05d' $$((10#$${last:-0} + 1))); \
	file=$$dir/$${next}_$(name).sql; \
	printf -- '-- +goose Up\n\n-- +goose Down\n' > $$file; \
	echo "criado $$file"

.PHONY: psql
psql: ## Abre um psql no banco local
	$(COMPOSE) exec postgres psql -U timetrack -d timetrack

## ---------- Contrato ----------

.PHONY: generate
generate: ## Gera o código Go (oapi-codegen e sqlc) e os tipos TS
	cd $(BACKEND) && go generate ./...
	pnpm generate

.PHONY: check-generated
check-generated: generate ## Falha se o código gerado não estiver commitado
	@git diff --exit-code -- $(BACKEND) packages/api-client \
		|| (echo "Código gerado desatualizado: rode 'make generate' e faça commit." && exit 1)

## ---------- Qualidade ----------

.PHONY: lint
lint: lint-go lint-web ## Roda todos os linters

.PHONY: lint-go
lint-go:
	@unformatted=$$(gofmt -l $(BACKEND)); \
	if [ -n "$$unformatted" ]; then echo "Arquivos sem gofmt:"; echo "$$unformatted"; exit 1; fi
	cd $(BACKEND) && go vet ./...

.PHONY: lint-web
lint-web:
	pnpm lint
	pnpm typecheck

.PHONY: test
test: test-go test-web ## Roda todos os testes

.PHONY: test-go
test-go:
	cd $(BACKEND) && go test -race ./...

.PHONY: test-web
test-web:
	pnpm test

## ---------- Build ----------

.PHONY: build
build: build-go build-web ## Compila api, worker e web para bin/ e apps/web/dist

.PHONY: build-go
build-go:
	mkdir -p bin
	cd $(BACKEND) && CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o ../bin/api ./cmd/api
	cd $(BACKEND) && CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o ../bin/worker ./cmd/worker

.PHONY: build-web
build-web:
	pnpm build

## ---------- Imagens de produção ----------

COMPOSE_PROD := docker compose -f docker-compose.prod.yml

.PHONY: images
images: ## Compila as imagens de produção (api, worker, web)
	VERSION=$(VERSION) COMMIT=$(COMMIT) $(COMPOSE_PROD) build

.PHONY: up-prod
up-prod: ## Sobe as imagens de produção juntas (web :8088)
	VERSION=$(VERSION) COMMIT=$(COMMIT) $(COMPOSE_PROD) up -d --build --wait
	@echo ""
	@echo "  Web: http://localhost:$${PROD_WEB_PORT:-8088}"

.PHONY: smoke-prod
smoke-prod: ## Confere web, proxy de /api e versão nas imagens de produção
	curl -fsS http://localhost:$${PROD_WEB_PORT:-8088}/ | grep -q '<div id="root">'
	curl -fsS http://localhost:$${PROD_WEB_PORT:-8088}/api/v1/health | grep -q '"status":"ok"'
	curl -fsS http://localhost:$${PROD_WEB_PORT:-8088}/api/v1/version

.PHONY: down-prod
down-prod: ## Derruba as imagens de produção e apaga os dados delas
	$(COMPOSE_PROD) --profile observability down --volumes

.PHONY: ci
ci: lint test build check-generated ## O mesmo que o CI roda
