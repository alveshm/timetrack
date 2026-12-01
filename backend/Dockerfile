# syntax=docker/dockerfile:1

# Imagens da API e do worker.
#
#   dev      hot reload pelo air; o docker-compose monta o repositório em /app
#   api      produção: binário estático em distroless, sem shell, usuário nonroot
#   worker   produção: idem, com /healthz em :8081 para a sonda do contêiner
#
# As duas imagens de produção trazem também o binário `migrate`. O deploy roda
# `migrate up` com a imagem da API antes de trocar a versão dos apps, porque a
# API e o worker recusam subir com migração pendente.
#
# O contexto de build é a raiz do repositório:
#   docker build -f backend/Dockerfile --target api \
#     --build-arg VERSION=1.2.3 --build-arg COMMIT=abc123 .

ARG GO_VERSION=1.24

FROM golang:${GO_VERSION}-alpine AS dev

RUN go install github.com/air-verse/air@v1.62.0

ENV CGO_ENABLED=0
WORKDIR /app/backend

CMD ["air", "-c", "air/api.toml"]

# ---------- produção ----------

FROM golang:${GO_VERSION}-alpine AS build

ENV CGO_ENABLED=0 GOWORK=off GOTOOLCHAIN=local
WORKDIR /src/backend

COPY backend/go.mod backend/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY backend/ ./
ARG VERSION=dev
ARG COMMIT=none
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    LDFLAGS="-s -w \
      -X github.com/alveshm/timetrack/backend/internal/buildinfo.Version=${VERSION} \
      -X github.com/alveshm/timetrack/backend/internal/buildinfo.Commit=${COMMIT}" \
 && go build -trimpath -ldflags "$LDFLAGS" -o /out/api ./cmd/api \
 && go build -trimpath -ldflags "$LDFLAGS" -o /out/worker ./cmd/worker \
 && go build -trimpath -ldflags "$LDFLAGS" -o /out/migrate ./cmd/migrate \
 && go build -trimpath -ldflags "-s -w" -o /out/healthcheck ./cmd/healthcheck

FROM gcr.io/distroless/static-debian12:nonroot AS runtime
COPY --from=build /out/healthcheck /usr/local/bin/healthcheck
COPY --from=build /out/migrate /usr/local/bin/migrate
ENV APP_ENV=production LOG_LEVEL=info
USER nonroot:nonroot

FROM runtime AS worker
ARG VERSION=dev
ARG COMMIT=none
LABEL org.opencontainers.image.title="timetrack-worker" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}"
COPY --from=build /out/worker /usr/local/bin/worker
ENV HEALTH_ADDR=:8081
EXPOSE 8081
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
  CMD ["healthcheck", "http://127.0.0.1:8081/healthz"]
ENTRYPOINT ["worker"]

# A API fica por último para ser o alvo padrão de `docker build` sem --target.
FROM runtime AS api
ARG VERSION=dev
ARG COMMIT=none
LABEL org.opencontainers.image.title="timetrack-api" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}"
COPY --from=build /out/api /usr/local/bin/api
ENV HTTP_ADDR=:8080
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
  CMD ["healthcheck", "http://127.0.0.1:8080/healthz"]
ENTRYPOINT ["api"]
