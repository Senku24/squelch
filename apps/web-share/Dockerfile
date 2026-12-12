# Build from the repository root: docker build -f apps/web-share/Dockerfile .
# Note: next/font downloads Bangers and Inter from Google Fonts at build time (self-hosted afterwards).
FROM node:26-alpine AS deps
RUN npm install -g pnpm@12.28.0
WORKDIR /src
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY packages/contracts/package.json packages/contracts/
COPY packages/openapi-ts/package.json packages/openapi-ts/
COPY apps/web-share/package.json apps/web-share/
RUN pnpm install --frozen-lockfile --filter web-share...

FROM deps AS build
COPY packages/contracts/ packages/contracts/
COPY apps/web-share/ apps/web-share/
ENV NEXT_TELEMETRY_DISABLED=1
RUN pnpm --filter web-share build

FROM node:26-alpine AS runtime
ENV NODE_ENV=production NEXT_TELEMETRY_DISABLED=1 HOSTNAME=0.0.0.0 PORT=3100
WORKDIR /app
COPY --from=build --chown=node:node /src/apps/web-share/.next/standalone ./
COPY --from=build --chown=node:node /src/apps/web-share/.next/static ./apps/web-share/.next/static
USER node
EXPOSE 3100
HEALTHCHECK --interval=15s --timeout=3s --retries=3 CMD wget -q -O /dev/null http://127.0.0.1:3100/healthz || exit 1
CMD ["node", "apps/web-share/server.js"]
