#!/usr/bin/env bash
# @@License : MIT
# Validate the built server and CLI binaries in a disposable Alpine application container.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
PROJECT_NAME="$(basename "$REPO_ROOT")"
PROJECT_ORG="$(basename "$(dirname "$REPO_ROOT")")"
INTERNAL_NAME="$(sed -nE 's/^internal_name:[[:space:]]*//p' "$REPO_ROOT/IDEA.md" | head -n1 | tr -d '[:space:]')"
INTERNAL_ORG="$(sed -nE 's/^internal_org:[[:space:]]*//p' "$REPO_ROOT/IDEA.md" | head -n1 | tr -d '[:space:]')"
INTERNAL_NAME="${INTERNAL_NAME:-$PROJECT_NAME}"
INTERNAL_ORG="${INTERNAL_ORG:-$PROJECT_ORG}"
BIN_DIR="${BINDIR:-binaries}"
GO_CACHE="${GO_CACHE:-${GOMODCACHE:-${HOME}/go/pkg/mod}}"
GO_BUILD="${GO_BUILD:-${GOCACHE:-${HOME}/.cache/go-build/${PROJECT_NAME}}}"
export GO_CACHE GO_BUILD
if [[ "$BIN_DIR" = /* ]]; then
  binary_dir="$BIN_DIR"
else
  binary_dir="$REPO_ROOT/$BIN_DIR"
fi
__random_suffix() { head -c 6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8; }
container="${PROJECT_NAME}-$(__random_suffix)"
network_suffix="$(__random_suffix)"
network="${PROJECT_NAME}-${network_suffix}"
network_subnet_octet="$((16#${network_suffix:0:2}))"
network_subnet="10.254.${network_subnet_octet}.0/24"
port_seed="$(head -c 2 /dev/urandom | od -An -tu2 | tr -d ' ')"
host_port="$((64000 + port_seed % 1000))"
base_url="http://172.17.0.1:${host_port}"
container_base_url='http://127.0.0.1:64580'
network_created=0
DOCKER_MEM="${DOCKER_MEM:-4g}"
DOCKER_CPUS="${DOCKER_CPUS:-2}"
DOCKER_CPU_SHARES="${DOCKER_CPU_SHARES:-256}"
DOCKER_TIMEOUT="${DOCKER_TIMEOUT:-3600}"
temp_root="${TMPDIR:-/tmp}/${PROJECT_ORG}"
temp_dir=''
runtime_data_dir=''
__cleanup() {
  docker rm -v -f "$container" >/dev/null 2>&1 || true
  if [[ $network_created -eq 1 ]]; then docker network rm "$network" >/dev/null 2>&1 || true; fi
  if [[ -n "$temp_dir" && -d "$temp_dir" ]]; then
    timeout -k 5 30 docker run --rm --user 0:0 \
      --volume "$temp_dir:/cleanup" \
      --entrypoint chown casjaysdev/go:latest \
      -R "$(id -u):$(id -g)" /cleanup
    rm -rf -- "$temp_dir"
  fi
}
trap __cleanup EXIT INT TERM
__on_error() {
  local status=$?
  if [[ -n "$container" && -n "$runtime_data_dir" ]]; then
    echo 'ERROR: Alpine server log:' >&2
    docker exec "$container" sh -c \
      'sed "s/Admin token (shown once): .*/Admin token (shown once): [REDACTED]/" "$1/server.log" 2>/dev/null || true; ps' \
      sh "$runtime_data_dir" >&2 || true
    docker inspect --format 'container={{.State.Status}} ports={{json .NetworkSettings.Ports}}' "$container" >&2 || true
    docker exec "$container" curl -q -LSs --max-time 3 -o /dev/null -w 'container_loopback_http=%{http_code}\n' http://127.0.0.1:64580/api/autodiscover >&2 || true
    curl -q -LSs --max-time 3 -o /dev/null -w 'host_published_http=%{http_code}\n' "$base_url/api/autodiscover" >&2 || true
  fi
  return "$status"
}
trap __on_error ERR

for tool in docker curl jq; do
  command -v "$tool" >/dev/null 2>&1 || {
    echo "ERROR: $tool is required" >&2
    exit 69
  }
done
if ! docker info >/dev/null 2>&1; then
  echo 'ERROR: Docker daemon is not reachable' >&2
  exit 69
fi
mkdir -p "$binary_dir" "$temp_root"
temp_dir="$(mktemp -d "$temp_root/${INTERNAL_NAME}-XXXXXX")"
chmod 0700 "$temp_dir"
mkdir -m 0700 "$temp_dir/config"

# Build only the Linux binaries used by this Alpine integration container.
bash "$SCRIPT_DIR/build-binaries.sh" "$binary_dir" linux
[[ -x "$binary_dir/$PROJECT_NAME" ]] || {
  echo "ERROR: missing server binary $binary_dir/$PROJECT_NAME" >&2
  exit 1
}
[[ -x "$binary_dir/$PROJECT_NAME-cli" ]] || {
  echo "ERROR: missing CLI binary $binary_dir/$PROJECT_NAME-cli" >&2
  exit 1
}

docker network create --driver bridge --subnet "$network_subnet" "$network" >/dev/null
network_created=1
timeout -k 30 "$DOCKER_TIMEOUT" docker run --detach --rm --name "$container" \
  --network "$network" --memory="$DOCKER_MEM" --cpus="$DOCKER_CPUS" --cpu-shares="$DOCKER_CPU_SHARES" \
  --publish "172.17.0.1:${host_port}:64580" \
  --volume "$temp_dir/config:/config" --tmpfs /tmp:rw,exec,size=512m,mode=1777 alpine:latest sleep infinity >/dev/null
docker exec "$container" apk add --no-cache curl bash file jq tor i2pd tzdata ca-certificates >/dev/null
docker cp "$binary_dir/$PROJECT_NAME" "$container:/usr/local/bin/$PROJECT_NAME"
docker cp "$binary_dir/$PROJECT_NAME-cli" "$container:/usr/local/bin/$PROJECT_NAME-cli"
docker exec "$container" chmod 0755 "/usr/local/bin/$PROJECT_NAME" "/usr/local/bin/$PROJECT_NAME-cli"
runtime_data_dir="$(docker exec --env INTERNAL_ORG="$INTERNAL_ORG" --env INTERNAL_NAME="$INTERNAL_NAME" \
  "$container" sh -c 'temp_parent="/tmp/$INTERNAL_ORG"; mkdir -p "$temp_parent"; mktemp -d "$temp_parent/$INTERNAL_NAME-XXXXXX"')"
docker exec "$container" chmod 0700 "$runtime_data_dir"

docker exec --detach "$container" sh -c 'env CONFIG_DIR=/config DATA_DIR="$1" "$2" --config /config --data "$1" --debug --address 0.0.0.0 --port 64580 > "$1/server.log" 2>&1' sh \
  "$runtime_data_dir" "/usr/local/bin/$PROJECT_NAME" >/dev/null
api_version=''
deadline=$(($(date +%s) + 90))
while (($(date +%s) < deadline)); do
  if api_version="$(curl -q -LSsf --max-time 5 -H 'Accept: application/json' \
    "${base_url}/api/autodiscover" 2>/dev/null |
    jq -er '.data.api.current_version | strings | select(length > 0)' 2>/dev/null)"; then break; fi
  sleep 2
done
if [[ -z "$api_version" ]]; then
  echo 'ERROR: compiled server did not become ready in Alpine' >&2
  docker logs "$container" >&2 || true
  docker exec "$container" sh -c 'sed "s/Admin token (shown once): .*/Admin token (shown once): [REDACTED]/" "$1/server.log" 2>/dev/null || true; ps' sh "$runtime_data_dir" >&2
  docker exec "$container" ps >&2 || true
  exit 1
fi
api="${base_url}/api/${api_version}"
health_url="$api/server/healthz"
__pass() { printf 'PASS: %s\n' "$1"; }
__fail() {
  printf 'ERROR: %s\n' "$1" >&2
  exit 1
}
__status_code() { curl -q -LSs -o /dev/null -w '%{http_code}' "$@"; }

# Basic binary and rename checks.
docker exec "$container" "$PROJECT_NAME" --version >/dev/null
docker exec "$container" "$PROJECT_NAME" --help >/dev/null
docker exec "$container" "$PROJECT_NAME-cli" --version >/dev/null
docker exec "$container" "$PROJECT_NAME-cli" --help >/dev/null
if output="$(docker exec "$container" "$PROJECT_NAME" --not-a-real-flag 2>&1)"; then
  __fail 'server accepted an unknown flag'
else
  status=$?
fi
[[ $status -eq 2 ]] || __fail "server usage error exited with $status instead of 2"
grep -F -- "Run $PROJECT_NAME --help for usage." <<<"$output" >/dev/null || __fail 'server usage error omitted its help hint'
docker exec "$container" file "/usr/local/bin/$PROJECT_NAME" >/dev/null
docker exec "$container" sh -c '
  set -e
  mkdir -p "/tmp/$1"
  dir="$(mktemp -d "/tmp/$1/$2-XXXXXX")"
  cp "/usr/local/bin/$3" "$dir/renamed-server"
  chmod +x "$dir/renamed-server"
  "$dir/renamed-server" --help 2>&1 | grep -F -- renamed-server >/dev/null
  cp "/usr/local/bin/$4" "$dir/renamed-cli"
  chmod +x "$dir/renamed-cli"
  "$dir/renamed-cli" --help 2>&1 | grep -F -- renamed-cli >/dev/null
' sh "$INTERNAL_ORG" "$INTERNAL_NAME" "$PROJECT_NAME" "$PROJECT_NAME-cli"
__pass 'version, help, binary metadata, and binary rename'

# Public API negotiation and the airport project routes.
health_response="$(curl -q -LSs -w '\n%{http_code}' -H 'Accept: application/json' "$health_url")"
health_status="${health_response##*$'\n'}"
if [[ "$health_status" != 200 ]]; then
  printf 'ERROR: API health returned HTTP %s: %s\n' "$health_status" "${health_response%$'\n'*}" >&2
  false
fi
health_body="${health_response%$'\n'*}"
if ! jq -e '.status' <<<"$health_body" >/dev/null; then
  printf 'ERROR: API health returned non-JSON content: %s\n' "$health_body" >&2
  false
fi
curl -q -LSsf "$health_url.txt" >/dev/null
curl -q -LSsf -H 'Accept: text/plain' "$health_url" >/dev/null
frontend_health="$(curl -q -LSs -w '\n%{http_code}' -H 'Accept: application/json' "$base_url/server/healthz")"
frontend_health_status="${frontend_health##*$'\n'}"
frontend_health_body="${frontend_health%$'\n'*}"
if [[ "$frontend_health_status" != 200 ]] || ! jq -e '.status' <<<"$frontend_health_body" >/dev/null; then
  printf 'ERROR: frontend health returned HTTP %s: %s\n' "$frontend_health_status" "$frontend_health_body" >&2
  false
fi
curl -q -LSsf -H 'Accept: text/plain' "$health_url" >/dev/null
curl -q -LSsf -H 'Accept: text/html' "$base_url/airports" | grep -i -- '<html' >/dev/null
search_response="$(curl -q -LSs -w '\n%{http_code}' -H 'Accept: application/json' "$api/airports/search?q=London")"
if [[ "${search_response##*$'\n'}" != 200 ]] || ! jq -e '.data' <<<"${search_response%$'\n'*}" >/dev/null; then
  printf 'ERROR: airport search returned HTTP %s: %s\n' "${search_response##*$'\n'}" "${search_response%$'\n'*}" >&2
  false
fi
about_response="$(curl -q -LSs -w '\n%{http_code}' -H 'Accept: application/json' "$api/server/about")"
if [[ "${about_response##*$'\n'}" != 200 ]] || ! jq -e '.data' <<<"${about_response%$'\n'*}" >/dev/null; then
  printf 'ERROR: server about returned HTTP %s: %s\n' "${about_response##*$'\n'}" "${about_response%$'\n'*}" >&2
  false
fi
__pass 'API health, .txt and Accept negotiation, airport search, about, and frontend routes'

operator_token="$(docker exec "$container" awk '
  /^server:[[:space:]]*$/ {inserver=1; child_indent=-1; next}
  /^[^[:space:]#]/ {inserver=0}
  inserver && /^[[:space:]]*[^[:space:]#][^:]*:/ {
    indent=match($0, /[^[:space:]]/) - 1
    if (child_indent < 0) child_indent=indent
    if (indent == child_indent && substr($0, indent + 1) ~ /^token:[[:space:]]*/) {
      sub(/^[[:space:]]*token:[[:space:]]*/, "")
      gsub(/[\"\047]/, "")
      print
      exit
    }
  }
' /config/secrets.yml)"
if [[ "$operator_token" != adm_* ]]; then
  docker exec "$container" sh -c '
    if [ -r /config/secrets.yml ]; then
      awk '\''/^[[:space:]]*[^#[:space:]][^:]*:/ {key=$0; sub(/:.*/, "", key); print key ": present"}'\'' /config/secrets.yml
    else
      echo "secrets.yml: unavailable"
    fi
  ' >&2
  __fail 'server.token was not read from secrets.yml'
fi
owner_response="$(curl -q -LSsf -H 'Accept: application/json' -H 'Content-Type: application/json' --data '{}' "$api/server/preferences/tokens/primary")"
owner_token="$(jq -er '.data.owner_token | strings | select(length > 0)' <<<"$owner_response")"
[[ "$owner_token" == own_* ]] || __fail 'primary owner token was not issued'
linked_response="$(curl -q -LSsf -H 'Accept: application/json' -H 'Content-Type: application/json' \
  -H "Authorization: Bearer $owner_token" \
  --data '{"name":"cli-read-only","scope":"read","expires":"never"}' \
  "$api/server/preferences/tokens")"
linked_token="$(jq -er '.data.linked_token | strings | select(length > 0)' <<<"$linked_response")"
[[ "$linked_token" == own_* ]] || __fail 'read-only linked token was not issued'
operator_routes="$(curl -q -LSsf -H "Authorization: Bearer $operator_token" \
  "$base_url/debug/routes" |
  jq -er '.data.routes[] | select(.route | startswith("/debug")) | .route' | sort -u)"
[[ -n "$operator_routes" ]] || __fail 'debug route inventory returned no operator routes'
while IFS= read -r route; do
  route_url="$base_url$route"
  expected_status=200
  case "$route" in
    /debug/error500) expected_status=500 ;;
    /debug/pprof/profile | /debug/pprof/trace) route_url="$route_url?seconds=1" ;;
  esac
  [[ "$(__status_code "$route_url")" == 401 ]] || __fail "$route did not reject a missing operator token with 401"
  [[ "$(__status_code -H 'Authorization: Bearer adm_wrong-test-token' "$route_url")" == 401 ]] || __fail "$route accepted an invalid operator token"
  [[ "$(__status_code -H "Authorization: Bearer $owner_token" "$route_url")" == 403 ]] || __fail "$route did not reject an owner token with 403"
  [[ "$(__status_code -H "Authorization: Bearer $operator_token" "$route_url")" == "$expected_status" ]] || __fail "$route did not return authenticated status $expected_status"
  query_url="$base_url$route?token=$operator_token"
  [[ "$(__status_code "$query_url")" == 401 ]] || __fail "$route accepted an operator token in a query string"
done <<<"$operator_routes"
__pass 'operator token five-case authentication checks for every mounted debug route'

cli="/usr/local/bin/$PROJECT_NAME-cli"
docker exec "$container" "$cli" --token "$linked_token" --server "$container_base_url" health >/dev/null
search_output="$(docker exec "$container" "$cli" --token "$linked_token" --format plain --server "$container_base_url" search London)"
grep -i -- London <<<"$search_output" >/dev/null
airport_output="$(docker exec "$container" "$cli" --token "$linked_token" --server "$container_base_url" get KJFK)"
grep -F -- KJFK <<<"$airport_output" >/dev/null
if output="$(docker exec "$container" "$cli" --token "$linked_token" --server "$container_base_url" get NOT-A-REAL-AIRPORT 2>&1)"; then
  __fail 'CLI accepted an unknown airport identifier'
fi
grep -Eqi -- '(not found|404|unknown)' <<<"$output" || __fail 'CLI unknown-airport failure did not explain the error'
__pass 'read-only CLI health/search reads and unknown-airport failure'

# Application-container Tor/I2P checks. Outbound bootstrap may be unavailable on CI runners.
health="$(curl -q -LSsf -H 'Accept: application/json' "$health_url")"
jq -e '.features.tor.enabled == true and (.features.tor.status | IN("starting", "healthy", "unavailable"))' \
  <<<"$health" >/dev/null || __fail 'Tor health contract is invalid in the Alpine application container'
jq -e '.features.i2p.enabled == true and .features.i2p.provider == "i2pd" and (.features.i2p.status | IN("starting", "healthy", "unavailable"))' \
  <<<"$health" >/dev/null || __fail 'I2P health contract is invalid in the Alpine application container'
for overlay in tor i2p; do
  overlay_status="$(jq -er ".features.${overlay}.status" <<<"$health")"
  if [[ "$overlay_status" == starting ]]; then
    wait_seconds="${TOR_WAIT:-300}"
    [[ "$overlay" == i2p ]] && wait_seconds="${I2P_WAIT:-600}"
    deadline=$(($(date +%s) + wait_seconds))
    while [[ "$overlay_status" == starting ]] && (($(date +%s) < deadline)); do
      sleep 3
      health="$(curl -q -LSsf --max-time 10 -H 'Accept: application/json' "$health_url")"
      overlay_status="$(jq -er ".features.${overlay}.status" <<<"$health")"
    done
  fi
  if [[ "$overlay_status" == healthy ]]; then
    __pass "$overlay health is healthy"
  elif [[ "$overlay_status" == starting || "$overlay_status" == unavailable ]]; then
    if [[ "${REQUIRE_OVERLAY:-0}" == 1 ]]; then __fail "$overlay did not become healthy and REQUIRE_OVERLAY=1"; fi
    printf 'SKIP: no outbound network (%s status: %s)\n' "$overlay" "$overlay_status" >&2
  else
    __fail "$overlay health status is unexpected: $overlay_status"
  fi
done
echo 'Docker Alpine binary suite completed successfully.'
