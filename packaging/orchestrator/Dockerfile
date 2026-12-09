# === Build stage =============================================================
# Generates the gRPC code (pkg/pb is gitignored) and compiles a static binary.
FROM golang:1.26-alpine AS build
RUN apk add --no-cache make protobuf protobuf-dev
RUN go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.11 \
 && go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.6.1

ENV PATH="/go/bin:${PATH}"

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN make proto \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/aegis-orchestrator ./cmd/orchestrator

# === Runtime stage ===========================================================
# Minimal Alpine with a non-root user owning the data directory. Chromium and a
# font set serve whitelist resource discovery.
# Sandbox risk (accepted): Chromium runs with --no-sandbox because its sandbox
# cannot start as non-root without user namespaces, so a renderer exploit on a
# whitelisted site would run inside this container. Sites are admin-chosen and
# the egress proxy limits reach.
FROM alpine:3.22
RUN apk add --no-cache chromium font-noto \
 && addgroup -S aegis \
 && adduser -S -G aegis -h /var/lib/aegis aegis \
 && mkdir -p /var/lib/aegis \
 && chown aegis:aegis /var/lib/aegis

COPY --from=build /out/aegis-orchestrator /usr/local/bin/aegis-orchestrator

# HTTP REST API and gRPC propagation server.
EXPOSE 8080 9090

# Defaults; override at runtime. Secrets and the lab key must be mounted, not
# baked into the image:
#   AEGIS_LAB_KEY, AEGIS_SESSION_SECRET, AEGIS_ADMIN_PASSWORD_FILE (required).
#   AEGIS_ADMIN_USERNAME defaults to admin.
# TLS is required by default: mount the certificate and key, and set
#   AEGIS_TLS_CERT, AEGIS_TLS_KEY. AEGIS_TLS_REQUIRED=false serves plaintext.
# Whitelist resource discovery (optional; defaults shown):
#   AEGIS_DISCOVERY_ENABLED=true, AEGIS_DISCOVERY_REFRESH=24h,
#   AEGIS_DISCOVERY_TICK=15m, AEGIS_DISCOVERY_RETRY=1h,
#   AEGIS_DISCOVERY_CHROME_PATH (empty = auto-detect).
# The machines registry is imported at runtime via POST /machines/import.
ENV AEGIS_ADDR=:8080 \
    AEGIS_GRPC_ADDR=:9090 \
    AEGIS_DB=/var/lib/aegis/aegis.db

VOLUME ["/var/lib/aegis"]

# The Orchestrator runs as PID 1 and does not reap orphaned processes. Run the
# container with an init process, `docker run --init` (or `init: true` in
# Compose), so that Chromium child processes left by discovery are reaped and
# never linger as zombies.
USER aegis
WORKDIR /var/lib/aegis

ENTRYPOINT ["/usr/local/bin/aegis-orchestrator"]
