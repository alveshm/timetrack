# syntax=docker/dockerfile:1

# Imagem de desenvolvimento do frontend (Vite com hot reload).
# O docker-compose monta o repositório em /app e guarda node_modules em volumes,
# então nada é copiado aqui. A imagem de produção chega no módulo M03.
FROM node:22-alpine AS dev

RUN npm install -g pnpm@10.28.0 \
 && pnpm config set store-dir /pnpm/store --global

WORKDIR /app
EXPOSE 5173

CMD ["sh", "-c", "pnpm install --frozen-lockfile && pnpm --filter @timetrack/web dev --host 0.0.0.0"]
