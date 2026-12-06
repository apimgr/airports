#!/usr/bin/env bash
# @@License : MIT
# On-demand, Docker-only browser E2E suite. This is intentionally outside make test.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
PROJECT_NAME="$(basename "$REPO_ROOT")"
PROJECT_ORG="$(sed -nE 's/^project_org:[[:space:]]*//p' "$REPO_ROOT/IDEA.md" | head -n1 | tr -d '[:space:]')"
INTERNAL_NAME="$(sed -nE 's/^internal_name:[[:space:]]*//p' "$REPO_ROOT/IDEA.md" | head -n1 | tr -d '[:space:]')"
PROJECT_ORG="${PROJECT_ORG:-$(basename "$(dirname "$REPO_ROOT")")}"
INTERNAL_NAME="${INTERNAL_NAME:-$PROJECT_NAME}"
DOCKER_MEM="${DOCKER_MEM:-4g}"
DOCKER_CPUS="${DOCKER_CPUS:-2}"
DOCKER_CPU_SHARES="${DOCKER_CPU_SHARES:-256}"
DOCKER_TIMEOUT="${DOCKER_TIMEOUT:-3600}"
TEMP_DIR=""
RUNNER_IMAGE=""
E2E_OPERATOR_TOKEN=""
COMPOSE_START_ATTEMPTED=0
CLEANED_UP=0
KEEP_TEMP=0

__random_suffix() {
  head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8
}

__pick_free_host_port() {
  local start offset candidate
  start=$((16#$(__random_suffix) % 1000))
  for ((offset = 0; offset < 1000; offset++)); do
    candidate=$((64000 + (start + offset) % 1000))
    if ! (exec 9<>"/dev/tcp/${HOST_BIND_ADDRESS}/${candidate}") 2>/dev/null; then
      printf '%s\n' "$candidate"
      return 0
    fi
  done
  return 1
}

__cleanup() {
  [[ $CLEANED_UP -eq 1 ]] && return
  CLEANED_UP=1
  if [[ $COMPOSE_START_ATTEMPTED -eq 1 && -n "$TEMP_DIR" && -d "$TEMP_DIR" ]]; then
    (cd "$TEMP_DIR" && docker compose -f docker-compose.yml -f docker-compose.local.yml down --rmi local -v --remove-orphans) >/dev/null 2>&1 || true
    if [[ $KEEP_TEMP -eq 0 ]]; then
      rm -rf -- "$TEMP_DIR"
    fi
  fi
  if [[ -n "$RUNNER_IMAGE" ]]; then
    docker image rm "$RUNNER_IMAGE" >/dev/null 2>&1 || true
  fi
}
trap __cleanup EXIT INT TERM

command -v docker >/dev/null 2>&1 || {
  echo "ERROR: docker is required" >&2
  exit 69
}
docker info >/dev/null 2>&1 || {
  echo "ERROR: Docker daemon is not reachable" >&2
  exit 69
}
docker compose version >/dev/null 2>&1 || {
  echo "ERROR: Docker Compose plugin is not available" >&2
  exit 69
}

COMPOSE_SRC="$REPO_ROOT/docker/docker-compose.test.yml"
[[ -f "$COMPOSE_SRC" ]] || {
  echo "ERROR: $COMPOSE_SRC not found" >&2
  exit 1
}
HOST_BIND_ADDRESS="172.17.0.1"
TEST_RUN_NAME="${PROJECT_NAME}-$(__random_suffix)"
TEST_HOST_PORT="$(__pick_free_host_port)" || {
  echo 'ERROR: no free host port is available in 64000-64999' >&2
  exit 1
}
export HOST_BIND_ADDRESS TEST_RUN_NAME TEST_HOST_PORT
for container_name in "${TEST_RUN_NAME}-app" "${TEST_RUN_NAME}-cache" "${TEST_RUN_NAME}-runner"; do
  if docker container inspect "$container_name" >/dev/null 2>&1; then
    echo "ERROR: refusing to run the E2E stack because container $container_name already exists" >&2
    exit 1
  fi
done
if docker network inspect "$TEST_RUN_NAME" >/dev/null 2>&1; then
  echo "ERROR: refusing to run the E2E stack because network $TEST_RUN_NAME already exists" >&2
  exit 1
fi
TEMP_ROOT="${TMPDIR:-/tmp}/${PROJECT_ORG}/${INTERNAL_NAME}/runs"
mkdir -p "$TEMP_ROOT"
TEMP_DIR="$(mktemp -d "$TEMP_ROOT/${INTERNAL_NAME}-XXXXXX")"
chmod 0700 "$TEMP_DIR"
TEMP_NAME="$(basename "$TEMP_DIR")"
mkdir -p "$TEMP_DIR/volumes/config/airports" "$TEMP_DIR/volumes/data"
chmod 0700 "$TEMP_DIR/volumes/config" "$TEMP_DIR/volumes/data"
chmod 0711 "$TEMP_DIR/volumes/config"
chown -R 1000:1000 "$TEMP_DIR/volumes/config" "$TEMP_DIR/volumes/data"
sed '\|      - ./volumes/data:/data:z|d' "$COMPOSE_SRC" >"$TEMP_DIR/docker-compose.yml"
cat >"$TEMP_DIR/volumes/config/airports/server.yml" <<'EOF'
server:
  mode: development
  healthz:
    root:
      enabled: true
EOF
chmod 600 "$TEMP_DIR/volumes/config/airports/server.yml"
chown 1000:1000 "$TEMP_DIR/volumes/config/airports/server.yml"
E2E_OPERATOR_TOKEN="adm_$(head -c 16 /dev/urandom | od -An -tx1 | tr -d ' \n')"
cat >"$TEMP_DIR/volumes/config/airports/secrets.yml" <<EOF
server:
  token: "$E2E_OPERATOR_TOKEN"
EOF
chmod 0600 "$TEMP_DIR/volumes/config/airports/secrets.yml"
chown 1000:1000 "$TEMP_DIR/volumes/config/airports/secrets.yml"
mkdir -p "$TEMP_DIR/volumes/config/airports/yaml.d"
chmod 700 "$TEMP_DIR/volumes/config/airports/yaml.d"
chown 1000:1000 "$TEMP_DIR/volumes/config/airports/yaml.d"
cat >"$TEMP_DIR/volumes/config/airports/yaml.d/security.yml" <<'EOF'
server:
  rate_limit:
    read:
      requests: 100000
      window: 60
    write:
      requests: 100000
      window: 60
    health:
      requests: 100000
      window: 60
    strict:
      requests: 100000
      window: 60
    auth_failures:
      requests: 100000
      window: 60
    global_burst: 100000
  security:
    abuse_detection:
      request_flood:
        multiplier: 100000
      auto_block_ip: false
      auto_alert: false
EOF
chmod 600 "$TEMP_DIR/volumes/config/airports/yaml.d/security.yml"
chown 1000:1000 "$TEMP_DIR/volumes/config/airports/yaml.d/security.yml"
cat >"$TEMP_DIR/docker-compose.local.yml" <<EOF
services:
  airports:
    image: ${TEST_RUN_NAME}-local
    pull_policy: build
    environment:
      DATA_DIR: /tmp/${PROJECT_ORG}/${TEMP_NAME}/data
    build:
      context: "$REPO_ROOT"
      dockerfile: docker/Dockerfile
    tmpfs:
      - /tmp:size=512m,mode=1777
      - /data:size=512m,mode=1777
networks:
  airports:
    internal: true
EOF
cat >"$TEMP_DIR/Dockerfile.e2e" <<'EOF'
FROM casjaysdev/go:latest
RUN apk add --no-cache chromium nss freetype harfbuzz ca-certificates ttf-freefont
WORKDIR /workspace
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/usr/local/share/go/pkg/mod \
    --mount=type=cache,target=/usr/local/share/go/cache \
    go mod download
COPY tests/e2e ./tests/e2e
ENV CHROME_BIN=/usr/bin/chromium-browser
ENV E2E_BASE_URL=http://airports
RUN --mount=type=cache,target=/usr/local/share/go/pkg/mod \
    --mount=type=cache,target=/usr/local/share/go/cache \
    go test -c -mod=mod -tags=e2e -o /usr/local/bin/airports-e2e.test ./tests/e2e/...
CMD ["/usr/local/bin/airports-e2e.test", "-test.count=1", "-test.timeout=8m"]
EOF
mkdir -p "$TEMP_DIR/runner/tests/e2e"
cp "$REPO_ROOT/go.mod" "$REPO_ROOT/go.sum" "$TEMP_DIR/runner/"
cp "$REPO_ROOT/tests/e2e/"*.go "$TEMP_DIR/runner/tests/e2e/"
cp -R "$REPO_ROOT/tests/e2e/vendor" "$TEMP_DIR/runner/tests/e2e/"

echo ">> Starting isolated Airports test server"
COMPOSE_START_ATTEMPTED=1
(cd "$TEMP_DIR" && docker compose -f docker-compose.yml -f docker-compose.local.yml up -d --build)
echo ">> Waiting for server readiness"
deadline=$(($(date +%s) + 120))
until [[ $(date +%s) -ge $deadline ]]; do
  AIRPORTS_CONTAINER="$(cd "$TEMP_DIR" && docker compose -f docker-compose.yml -f docker-compose.local.yml ps -q airports)"
  if [[ -n "$AIRPORTS_CONTAINER" && "$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$AIRPORTS_CONTAINER" 2>/dev/null || true)" == healthy ]]; then
    break
  fi
  sleep 2
done
if [[ -z "$AIRPORTS_CONTAINER" || "$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$AIRPORTS_CONTAINER" 2>/dev/null || true)" != healthy ]]; then
  echo "ERROR: Airports test server did not become healthy" >&2
  (cd "$TEMP_DIR" && docker compose logs --tail=200) || true
  exit 1
fi
E2E_SERVER_IP="$(docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$AIRPORTS_CONTAINER" 2>/dev/null || true)"
E2E_NETWORK="$(docker inspect --format '{{range $name, $config := .NetworkSettings.Networks}}{{$name}}{{end}}' "$AIRPORTS_CONTAINER" 2>/dev/null || true)"
if [[ -z "$E2E_SERVER_IP" || -z "$E2E_NETWORK" ]]; then
  echo "ERROR: could not determine the Airports test server network address" >&2
  (cd "$TEMP_DIR" && docker compose logs --tail=200) || true
  exit 1
fi

echo ">> Running SSR, no-JS browser, and full-JS browser scenarios in Docker"
if [[ -n "${E2E_TEST_RUN:-}" ]]; then
  echo ">> Restricting this diagnostic run to: $E2E_TEST_RUN"
fi
mkdir -p "$TEMP_DIR/artifacts"
chmod 700 "$TEMP_DIR/artifacts"
RUNNER_IMAGE="airports-e2e-$(__random_suffix)"
docker build --progress=plain --tag "$RUNNER_IMAGE" --file "$TEMP_DIR/Dockerfile.e2e" "$TEMP_DIR/runner"
# The single-quoted body intentionally defers variable expansion to Docker's shell.
# shellcheck disable=SC2016
if timeout -k 30 "$DOCKER_TIMEOUT" docker run --rm --no-healthcheck \
  --name "${TEST_RUN_NAME}-runner" --memory="$DOCKER_MEM" --cpus="$DOCKER_CPUS" --cpu-shares="$DOCKER_CPU_SHARES" \
  --network "$E2E_NETWORK" \
  -e "E2E_BASE_URL=http://${E2E_SERVER_IP}" \
  -e "E2E_OPERATOR_TOKEN=$E2E_OPERATOR_TOKEN" \
  -e "E2E_TEST_RUN=${E2E_TEST_RUN:-}" -e "E2E_TEST_VERBOSE=${E2E_TEST_VERBOSE:-0}" \
  -e E2E_TEMP_ORG="$PROJECT_ORG" -e E2E_TEMP_NAME="$INTERNAL_NAME" \
  -e E2E_ARTIFACT_DIR=/artifacts -v "$TEMP_DIR/artifacts:/artifacts" \
  --entrypoint sh "$RUNNER_IMAGE" -c '
    set -eu
    temp_parent="${TMPDIR:-/tmp}/${E2E_TEMP_ORG}/${E2E_TEMP_NAME}/runs"
    mkdir -p "$temp_parent"
    temp_dir="$(mktemp -d "$temp_parent/${E2E_TEMP_NAME}-XXXXXX")"
    chmod 0700 "$temp_dir"
    export TMPDIR="$temp_dir"
    set -- -test.count=1 -test.timeout=8m
    if [ -n "${E2E_TEST_RUN:-}" ]; then set -- "$@" -test.run "$E2E_TEST_RUN"; fi
    if [ "${E2E_TEST_VERBOSE:-0}" = 1 ]; then set -- "$@" -test.v; fi
    if /usr/local/bin/airports-e2e.test "$@"; then
      result=0
    else
      result=$?
    fi
    rm -rf -- "$temp_dir"
    exit "$result"
  ' >"$TEMP_DIR/e2e.log" 2>&1; then
  cat "$TEMP_DIR/e2e.log"
else
  run_status=$?
  cat "$TEMP_DIR/e2e.log"
  (cd "$TEMP_DIR" && docker compose -f docker-compose.yml -f docker-compose.local.yml logs --tail=200 >"$TEMP_DIR/server.log") || true
  KEEP_TEMP=1
  echo "ERROR: E2E failed; logs and browser artifacts retained in $TEMP_DIR" >&2
  exit "$run_status"
fi
