FROM golang:1.25-bookworm AS backend
WORKDIR /src
COPY apps/server-go/go.mod apps/server-go/go.sum ./
RUN go mod download
COPY apps/server-go ./
RUN go build -trimpath -o /reelshelf ./cmd/reelshelf

FROM node:24-bookworm-slim AS frontend
WORKDIR /app
RUN corepack enable     && corepack prepare pnpm@11.25.0 --activate

COPY package.json pnpm-lock.yaml pnpm-workspace.yaml tsconfig.base.json ./
COPY apps/web/package.json apps/web/package.json
COPY packages/contracts/package.json packages/contracts/package.json
RUN pnpm --filter @reelshelf/web... install --frozen-lockfile

COPY apps/web apps/web
COPY packages/contracts packages/contracts
RUN pnpm --filter @reelshelf/web... build

FROM debian:bookworm-slim AS runtime
WORKDIR /app
ENV HOST=0.0.0.0     PORT=3000     DATABASE_PATH=/data/reelshelf.sqlite     REELSHELF_ROOT=/app

RUN apt-get update     && apt-get install -y --no-install-recommends ca-certificates     && rm -rf /var/lib/apt/lists/*     && mkdir -p /data     && chown 1000:1000 /data

COPY --from=backend /reelshelf /usr/local/bin/reelshelf
COPY --from=frontend /app/apps/web/dist ./apps/web/dist
COPY apps/server-go/migrations/*.sql ./apps/server-go/migrations/
COPY apps/server-go/migrations/meta/_journal.json ./apps/server-go/migrations/meta/_journal.json

USER 1000:1000

EXPOSE 3000
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s     CMD ["/usr/local/bin/reelshelf", "healthcheck"]

ENTRYPOINT ["/usr/local/bin/reelshelf"]
CMD ["serve"]
