# Сборка приложения
FROM node:24-bookworm-slim AS build

WORKDIR /app

# Менеджер пакетов и инструменты для нативных зависимостей
RUN corepack enable \
    && corepack prepare pnpm@11.25.0 --activate

COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY apps/server/package.json apps/server/package.json
COPY apps/web/package.json apps/web/package.json
COPY packages/contracts/package.json packages/contracts/package.json

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        python3 \
        make \
        g++ \
    && rm -rf /var/lib/apt/lists/*

RUN pnpm install --frozen-lockfile

# Исходники, сборка и production-зависимости сервера
COPY . .

RUN pnpm build \
    && pnpm --filter @reelshelf/server deploy --legacy --prod /runtime


# Запуск приложения
FROM node:24-bookworm-slim AS runtime

WORKDIR /app

ENV NODE_ENV=production \
    HOST=0.0.0.0 \
    PORT=3000 \
    DATABASE_PATH=/data/reelshelf.sqlite \
    MEDIA_ROOT=/media

COPY --from=build --chown=node:node /runtime ./apps/server
COPY --from=build --chown=node:node /app/apps/web/dist ./apps/web/dist

# Постоянные данные и запуск без root
RUN mkdir -p /data /media \
    && chown node:node /data /media

USER node

EXPOSE 3000

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s \
    CMD ["node", "apps/server/dist/healthcheck.js"]

CMD ["node", "apps/server/dist/index.js"]
