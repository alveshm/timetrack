# syntax=docker/dockerfile:1

# Imagem de desenvolvimento da API e do worker, com hot reload pelo air.
# O docker-compose monta o repositório em /app, então nada é copiado aqui.
# As imagens de produção chegam no módulo M03, como novos estágios deste arquivo.
FROM golang:1.24-alpine AS dev

RUN go install github.com/air-verse/air@v1.62.0

ENV CGO_ENABLED=0
WORKDIR /app/backend

CMD ["air", "-c", "air/api.toml"]
