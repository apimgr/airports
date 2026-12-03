# =============================================================================
# Build Stage - Compile Go binary (cross-compile via BuildKit args)
# =============================================================================
FROM --platform=$BUILDPLATFORM casjaysdev/go:latest AS builder

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
# BUILD_EPOCH is the single embedded time source; BuildDate is derived from it at process start
ARG BUILD_EPOCH
ARG COMMIT_ID
# Optional: set via --build-arg OFFICIAL_SITE=... (site.txt wins in CI); empty by default
ARG OFFICIAL_SITE

WORKDIR /build

# Copy go.mod first for layer caching
COPY go.mod go.sum ./
RUN go mod download

# Copy source and build server + client
COPY . .
RUN set -eu; \
    PROJECT_TMP_DIR="${TMPDIR:-$HOME/.local/tmp}/apimgr/airports"; \
    mkdir -p "$PROJECT_TMP_DIR/runs"; \
    RUN_DIR=$(mktemp -d "$PROJECT_TMP_DIR/runs/docker-build-XXXXXX"); \
    trap 'rm -r -- "$RUN_DIR"' EXIT; \
    mkdir -p "$RUN_DIR/generated-api"; \
    CGO_ENABLED=0 GOFLAGS=-buildvcs=false GOOS=linux GOARCH=amd64 go run ./src/swagger/cmd/openapi-gen -output "$RUN_DIR/generated-api/openapi.json" -graphql-output "$RUN_DIR/generated-api/schema.graphql"; \
    cmp -- src/swagger/openapi.json "$RUN_DIR/generated-api/openapi.json"; \
    cmp -- src/graphql/schema.graphql "$RUN_DIR/generated-api/schema.graphql"
RUN CGO_ENABLED=0 GOFLAGS=-buildvcs=false GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build \
        -trimpath \
        -ldflags "-s -w -X 'main.Version=${VERSION}' -X 'main.CommitID=${COMMIT_ID}' -X 'main.BuildEpoch=${BUILD_EPOCH}' -X 'main.OfficialSite=${OFFICIAL_SITE}'" \
        -o /out/airports ./src && \
    if [ -d src/client ]; then \
        CGO_ENABLED=0 GOFLAGS=-buildvcs=false GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
        go build \
            -trimpath \
            -ldflags "-s -w -X 'main.Version=${VERSION}' -X 'main.CommitID=${COMMIT_ID}' -X 'main.BuildEpoch=${BUILD_EPOCH}' -X 'main.OfficialSite=${OFFICIAL_SITE}'" \
            -o /out/airports-cli ./src/client; \
    fi

# =============================================================================
# Runtime Stage - Minimal Alpine image
# =============================================================================
FROM alpine:latest

ARG VERSION=dev
ARG BUILD_DATE
ARG BUILD_EPOCH
ARG COMMIT_ID
ARG LICENSE=MIT

# No LABEL blocks — all image metadata is applied as OCI annotations at build
# time by CI (--label/--annotation flags / docker/metadata-action). LABEL only
# attaches to per-platform layers and is invisible on multiarch pulls.
# See AI.md PART 26 → OCI Meta Labels / Multi-Arch Image Annotations.

# Upgrade base-image packages first (picks up patched libssl3/libcrypto3
# etc. that alpine:latest may have baked in at an older patch level), then
# install required runtime packages per spec
RUN apk upgrade --no-cache && \
    apk add --no-cache \
        git \
        curl \
        bash \
        tini \
        tor \
        i2pd \
        tzdata \
        ca-certificates \
        shadow

# NO directory creation - binary handles ALL setup based on env vars.
# Docker volume mounts auto-create mount points.

# Copy server (always present) and client (optional)
COPY --from=builder /out/airports     /usr/local/bin/airports
COPY --from=builder /out/             /tmp/builder-out/
RUN if [ -f /tmp/builder-out/airports-cli ]; then \
        cp /tmp/builder-out/airports-cli /usr/local/bin/airports-cli; \
    fi && rm -rf /tmp/builder-out

# Container filesystem overlay (entrypoint.sh, service configs, etc.)
COPY docker/rootfs/ /

RUN chmod 755 /usr/local/bin/*

# MODE is never baked into the image; the binary defaults to production and
# compose sets MODE explicitly per AI.md PART 26.
ENV TZ=America/New_York \
    PORT=80

EXPOSE 80

STOPSIGNAL SIGRTMIN+3

HEALTHCHECK --start-period=10m --interval=5m --timeout=15s --retries=3 \
    CMD /usr/local/bin/airports --status || exit 1

# tini propagates SIGTERM and reaps zombies; entrypoint handles startup
ENTRYPOINT [ "tini", "-p", "SIGTERM", "--", "/usr/local/bin/entrypoint.sh" ]
