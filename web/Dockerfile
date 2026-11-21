# The dashboard image for the compose deployment (ADR 0027): a static build whose API
# base is the same origin, served by nginx which also proxies /v1 to the api service.
# `VITE_API_BASE=.` is the same-origin sentinel resolveApiBase understands.
# Pinned by digest like server/Dockerfile; upgrade the same way.
FROM node:20-alpine@sha256:fb4cd12c85ee03686f6af5362a0b0d56d50c58a04632e6c0fb8363f609372293 AS build
WORKDIR /app
RUN npm install -g pnpm@9
COPY package.json pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY . .
RUN VITE_API_BASE=. pnpm build

FROM nginx:1.27-alpine@sha256:65645c7bb6a0661892a8b03b89d0743208a18dd2f3f17a54ef4b76fb8e2f2a10
COPY --from=build /app/dist /usr/share/nginx/html
COPY web.conf /etc/nginx/conf.d/default.conf
