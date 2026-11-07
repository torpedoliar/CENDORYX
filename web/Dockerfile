# The dashboard image for the compose deployment (ADR 0027): a static build whose API
# base is the same origin, served by nginx which also proxies /v1 to the api service.
# `VITE_API_BASE=.` is the same-origin sentinel resolveApiBase understands.
FROM node:20-alpine AS build
WORKDIR /app
RUN npm install -g pnpm@9
COPY package.json pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY . .
RUN VITE_API_BASE=. pnpm build

FROM nginx:1.27-alpine
COPY --from=build /app/dist /usr/share/nginx/html
COPY web.conf /etc/nginx/conf.d/default.conf
