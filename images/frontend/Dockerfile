# syntax=docker/dockerfile:1

# SPDX-License-Identifier: AGPL-3.0-only

FROM node:24-bookworm-slim AS builder
WORKDIR /src/frontend
COPY frontend/package*.json ./
RUN npm ci
COPY frontend/ ./
COPY design/tokens.json design/avatar_fixtures.json /src/design/
ENV BOTBOX_STANDALONE=1 NEXT_TELEMETRY_DISABLED=1 API_BACKEND_URL=http://api:8080
RUN mkdir -p public && npm run build

FROM node:24-bookworm-slim
WORKDIR /app
ENV NODE_ENV=production NEXT_TELEMETRY_DISABLED=1 HOSTNAME=0.0.0.0 PORT=3000
COPY --from=builder --chown=node:node /src/frontend/.next/standalone/ ./
COPY --from=builder --chown=node:node /src/frontend/.next/static/ ./frontend/.next/static/
COPY --from=builder --chown=node:node /src/frontend/public/ ./frontend/public/
USER node
CMD ["node", "frontend/server.js"]
