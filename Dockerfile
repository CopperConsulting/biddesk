# biddesk — container image (Docker and Podman, same file).
#
# The Go server serves the API and the built Vue frontend from one
# process, so this file builds ONE image that runs the whole app:
#   docker build -t biddesk .          # or: podman build -t biddesk .
#   docker run -p 8080:8080 biddesk    # or: podman run -p 8080:8080 biddesk
#
# compose.yaml splits the same build into two services (backend +
# frontend) for the multi-service deployment; both targets come from
# this file, so there is only one Dockerfile to keep in sync.
#
# No secrets, no keys, no model in the image: the image never
# downloads a model and never requires Ollama at runtime. AI defaults
# to rules-only; a model is opt-in via BIDDESK_AI_PROVIDER +
# BIDDESK_AI_BASE_URL (see README.md).
#
# Stage 1 — build the Vue 3 frontend (frontend/dist).
FROM node:20-alpine AS frontend-build
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

# Stage 2 — build the Go backend (static binary, no CGO).
FROM golang:1.27-alpine AS backend-build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -o /out/biddesk .

# Stage 3 — frontend service: nginx serves the built dashboard and
# proxies /api to the backend service (see compose.yaml).
FROM nginx:alpine AS frontend
COPY frontend/nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=frontend-build /src/frontend/dist /usr/share/nginx/html
EXPOSE 80

# Stage 4 (default) — backend service / single image: the Go server
# serves the API and the built frontend at :8080. Minimal final
# image (Alpine + CA certs for the LaPAC HTTPS sync). Runs as a
# non-root user; live data lives in /app/data (a volume in compose).
FROM alpine:3.21 AS backend
RUN apk add --no-cache ca-certificates \
    && adduser -D -u 10001 biddesk
WORKDIR /app
COPY --from=backend-build /out/biddesk /app/biddesk
COPY --from=frontend-build /src/frontend/dist /app/frontend/dist
# Empty seed: first start creates an empty store; POST /api/sync (or
# the 6h background sync) fills it from live LaPAC data. To seed from
# an ops file instead, mount it and set BIDDESK_SEED_FILE to its path.
COPY seed/bids.json /app/seed/bids.json
RUN mkdir -p /app/data && chown -R biddesk:biddesk /app
USER biddesk
ENV BIDDESK_PORT=8080 \
    BIDDESK_DATA_DIR=/app/data \
    BIDDESK_SEED_FILE=/app/seed/bids.json \
    BIDDESK_SYNC_INTERVAL=6h
EXPOSE 8080
VOLUME ["/app/data"]
CMD ["/app/biddesk"]
