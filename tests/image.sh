#!/usr/bin/env bash
# @@License : MIT
# Smoke-test a built Airports image and its JSON health contract.
set -euo pipefail

PROJECT_NAME="$(basename "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)")"
IMAGE="${DOCKER_TEST_IMAGE:-${PROJECT_NAME}:latest}"
suffix="$(head -c 6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)"
container="${PROJECT_NAME}-${suffix}"
network_suffix="$(head -c 6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)"
network="${PROJECT_NAME}-${network_suffix}"
network_subnet_octet="$((16#${network_suffix:0:2}))"
network_subnet="10.254.${network_subnet_octet}.0/24"
dependency_suffix="$(head -c 6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)"
dependency_container="${PROJECT_NAME}-${dependency_suffix}"
network_created=0
port_seed="$(head -c 2 /dev/urandom | od -An -tu2 | tr -d ' ')"
host_port="$((64000 + port_seed % 1000))"
base_url="http://172.17.0.1:${host_port}"
DOCKER_MEM="${DOCKER_MEM:-4g}"
DOCKER_CPUS="${DOCKER_CPUS:-2}"
DOCKER_CPU_SHARES="${DOCKER_CPU_SHARES:-256}"
DOCKER_TIMEOUT="${DOCKER_TIMEOUT:-3600}"
cleanup() {
  docker rm -v -f "$container" >/dev/null 2>&1 || true
  if [[ $network_created -eq 1 ]]; then docker network rm "$network" >/dev/null 2>&1 || true; fi
}
trap cleanup EXIT INT TERM

command -v docker >/dev/null 2>&1 || {
  echo 'ERROR: docker is required' >&2
  exit 69
}
command -v curl >/dev/null 2>&1 || {
  echo 'ERROR: curl is required' >&2
  exit 69
}
command -v jq >/dev/null 2>&1 || {
  echo 'ERROR: jq is required' >&2
  exit 69
}
# shellcheck disable=SC2016 # $c is expanded inside the container's shell.
timeout -k 30 "$DOCKER_TIMEOUT" docker run --rm --no-healthcheck --name "$dependency_container" \
  --network none --memory="$DOCKER_MEM" --cpus="$DOCKER_CPUS" --cpu-shares="$DOCKER_CPU_SHARES" \
  --entrypoint sh "$IMAGE" -c 'for c in bash curl tor i2pd tini; do command -v "$c" >/dev/null || exit 1; done' || {
  echo "ERROR: image $IMAGE is missing a required runtime command" >&2
  exit 1
}
docker network create --driver bridge --subnet "$network_subnet" "$network" >/dev/null
network_created=1
timeout -k 30 "$DOCKER_TIMEOUT" docker run --detach --rm --no-healthcheck --name "$container" \
  --network "$network" --memory="$DOCKER_MEM" --cpus="$DOCKER_CPUS" --cpu-shares="$DOCKER_CPU_SHARES" \
  --tmpfs /tmp:rw,exec,size=512m,mode=1777 \
  --env CONFIG_DIR=/tmp/apimgr/airports-test/config \
  --env DATA_DIR=/tmp/apimgr/airports-test/data \
  --env CACHE_DIR=/tmp/apimgr/airports-test/cache \
  --env LOG_DIR=/tmp/apimgr/airports-test/logs \
  --publish "172.17.0.1:${host_port}:80" "$IMAGE" >/dev/null

api_version=''
deadline=$(($(date +%s) + 90))
while (($(date +%s) < deadline)); do
  if api_version="$(curl -q -LSsf --max-time 5 -H 'Accept: application/json' "${base_url}/api/autodiscover" | jq -er '.data.api.current_version | strings | select(length > 0)' 2>/dev/null)"; then
    break
  fi
  sleep 2
done
if [[ -z "$api_version" ]]; then
  echo "ERROR: image $IMAGE did not serve API autodiscovery" >&2
  exit 1
fi
health_url="${base_url}/api/${api_version}/server/healthz"
health=''
deadline=$(($(date +%s) + 90))
while (($(date +%s) < deadline)); do
  if health="$(curl -q -LSsf --max-time 5 -H 'Accept: application/json' "$health_url" 2>/dev/null)" && jq -e '.status' >/dev/null <<<"$health"; then
    break
  fi
  sleep 2
done
if [[ -z "$health" ]]; then
  echo "ERROR: image $IMAGE did not return JSON health at /api/${api_version}/server/healthz" >&2
  exit 1
fi

tor_status="$(jq -er '.features.tor.status' <<<"$health")"
deadline=$(($(date +%s) + ${TOR_WAIT:-180}))
while [[ "$tor_status" == starting ]] && (($(date +%s) < deadline)); do
  sleep 3
  health="$(curl -q -LSsf --max-time 10 -H 'Accept: application/json' "$health_url")"
  tor_status="$(jq -er '.features.tor.status' <<<"$health")"
done
if [[ "$tor_status" == healthy ]]; then
  echo "PASS: image JSON health and Tor status healthy"
elif [[ "$tor_status" == starting || "$tor_status" == unavailable ]]; then
  if [[ "${REQUIRE_OVERLAY:-0}" == 1 ]]; then
    echo "ERROR: Tor status is $tor_status; REQUIRE_OVERLAY=1 requires healthy" >&2
    exit 1
  fi
  echo "SKIP: no outbound network (Tor status: $tor_status)" >&2
else
  echo "ERROR: unexpected Tor status: $tor_status" >&2
  exit 1
fi
