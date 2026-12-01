# syntax=docker/dockerfile:1

# Imagens do frontend.
#
#   dev    Vite com hot reload; o docker-compose monta o repositório em /app e
#          guarda node_modules em volumes, então nada é copiado
#   prod   build estático servido pelo nginx, que também encaminha /api para a
#          API (API_UPSTREAM), para o navegador falar com uma origem só
#
# O contexto de build é a raiz do repositório:
#   docker build -f apps/web/Dockerfile --target prod .

ARG NODE_VERSION=22
ARG PNPM_VERSION=10.28.0

FROM node:${NODE_VERSION}-alpine AS dev
ARG PNPM_VERSION

RUN npm install -g pnpm@${PNPM_VERSION} \
 && pnpm config set store-dir /pnpm/store --global

WORKDIR /app
EXPOSE 5173

CMD ["sh", "-c", "pnpm install --frozen-lockfile && pnpm --filter @timetrack/web dev --host 0.0.0.0"]

# ---------- produção ----------

FROM node:${NODE_VERSION}-alpine AS build
ARG PNPM_VERSION

RUN npm install -g pnpm@${PNPM_VERSION}
WORKDIR /app

# Só os manifestos primeiro, para o install ficar em cache enquanto eles não mudam.
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml tsconfig.base.json ./
COPY apps/web/package.json apps/web/
COPY packages/api-client/package.json packages/api-client/
RUN --mount=type=cache,id=pnpm-store,target=/root/.local/share/pnpm/store \
    pnpm install --frozen-lockfile --filter @timetrack/web...

COPY packages/api-client packages/api-client
COPY apps/web apps/web
RUN pnpm --filter @timetrack/web build

FROM nginxinc/nginx-unprivileged:1.27-alpine AS prod
ARG VERSION=dev
ARG COMMIT=none
LABEL org.opencontainers.image.title="timetrack-web" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}"

# A imagem oficial do nginx roda envsubst em /etc/nginx/templates na subida.
ENV API_UPSTREAM=http://api:8080 \
    NGINX_ENVSUBST_FILTER=^API_UPSTREAM$
COPY apps/web/nginx/default.conf.template /etc/nginx/templates/default.conf.template
COPY --from=build /app/apps/web/dist /usr/share/nginx/html

EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --retries=3 \
  CMD ["wget", "-q", "--spider", "http://127.0.0.1:8080/nginx-health"]
