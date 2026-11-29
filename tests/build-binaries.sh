#!/usr/bin/env bash
# @@License : MIT
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
PROJECT_NAME="$(basename "$REPO_ROOT")"
PROJECT_ORG="$(basename "$(dirname "$REPO_ROOT")")"
INTERNAL_NAME="$(sed -nE 's/^internal_name:[[:space:]]*//p' "$REPO_ROOT/IDEA.md" | head -n1 | tr -d '[:space:]')"
INTERNAL_ORG="$(sed -nE 's/^internal_org:[[:space:]]*//p' "$REPO_ROOT/IDEA.md" | head -n1 | tr -d '[:space:]')"
INTERNAL_NAME="${INTERNAL_NAME:-$PROJECT_NAME}"
PROJECT_ORG="${INTERNAL_ORG:-$PROJECT_ORG}"
OUTPUT_DIR="${1:?binary output directory is required}"
TARGET_OS="${2:-linux}"
TARGET_ARCH="${3:-$(uname -m)}"
GO_CACHE="${GO_CACHE:-${GOMODCACHE:-${HOME}/go/pkg/mod}}"
GO_BUILD="${GO_BUILD:-${GOCACHE:-${HOME}/.cache/go-build/${PROJECT_NAME}}}"
DOCKER_MEM="${DOCKER_MEM:-4g}"
DOCKER_CPUS="${DOCKER_CPUS:-2}"
DOCKER_CPU_SHARES="${DOCKER_CPU_SHARES:-256}"
DOCKER_TIMEOUT="${DOCKER_TIMEOUT:-3600}"

case "$TARGET_ARCH" in
  x86_64 | x86-64) TARGET_ARCH=amd64 ;;
  aarch64 | arm64) TARGET_ARCH=arm64 ;;
esac

build_version="${VERSION:-}"
if [[ -z "$build_version" && -r "$REPO_ROOT/release.txt" ]]; then
  build_version="$(tr -d '[:space:]' <"$REPO_ROOT/release.txt")"
fi
if [[ -z "$build_version" ]]; then
  build_version="$(git -C "$REPO_ROOT" rev-parse --short=7 HEAD 2>/dev/null || printf devel)"
fi
commit_id="$(git -C "$REPO_ROOT" rev-parse --short=7 HEAD 2>/dev/null || printf N/A)"
build_epoch="$(date -u +%s)"
official_site="${OFFICIAL_SITE:-}"
if [[ -r "$REPO_ROOT/site.txt" ]]; then
  official_site="$(cat "$REPO_ROOT/site.txt")"
fi
server_ldflags="-X main.Version=$build_version -X main.CommitID=$commit_id -X main.BuildEpoch=$build_epoch -X main.OfficialSite=$official_site"
client_ldflags="-X main.Version=$build_version -X main.CommitID=$commit_id -X main.BuildEpoch=$build_epoch -X main.OfficialSite=$official_site"
suffix="$(head -c 6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)"

mkdir -p "$OUTPUT_DIR" "$GO_CACHE" "$GO_BUILD"
temp_parent="${TMPDIR:-/tmp}/${PROJECT_ORG}"
mkdir -p "$temp_parent"
build_temp_dir="$(mktemp -d "$temp_parent/${INTERNAL_NAME}-XXXXXX")"
chmod 0700 "$build_temp_dir"
cleanup() {
  if [[ -n "$build_temp_dir" && -d "$build_temp_dir" ]]; then
    rm -rf -- "$build_temp_dir"
  fi
}
trap cleanup EXIT INT TERM
# The single-quoted body intentionally defers variable expansion to Docker's shell.
# shellcheck disable=SC2016
timeout -k 30 "$DOCKER_TIMEOUT" docker run --rm --no-healthcheck --name "${PROJECT_NAME}-${suffix}" \
  --memory="$DOCKER_MEM" --cpus="$DOCKER_CPUS" --cpu-shares="$DOCKER_CPU_SHARES" \
  --volume "$REPO_ROOT:/build:ro" --volume "$OUTPUT_DIR:/out" \
  --volume "$GO_CACHE:/usr/local/share/go/pkg/mod" --volume "$GO_BUILD:/usr/local/share/go/cache" \
  --volume "$build_temp_dir:/buildtmp" \
  --workdir /build --env CGO_ENABLED=0 --env GOFLAGS=-buildvcs=false \
  --env TMPDIR=/buildtmp \
  --env "BUILD_OS=$TARGET_OS" --env "BUILD_ARCH=$TARGET_ARCH" \
  --env "SERVER_LDFLAGS=$server_ldflags" --env "CLIENT_LDFLAGS=$client_ldflags" \
  casjaysdev/go:latest sh -c '
    set -e
    mkdir -p "$TMPDIR"
    go mod download
    GOOS="$BUILD_OS" GOARCH="$BUILD_ARCH" go build -buildvcs=false -gcflags "all=-N -l" -ldflags "$SERVER_LDFLAGS" -o "/out/airports" ./src
    if [ -d src/client ]; then
      GOOS="$BUILD_OS" GOARCH="$BUILD_ARCH" go build -buildvcs=false -gcflags "all=-N -l" -ldflags "$CLIENT_LDFLAGS" -o "/out/airports-cli" ./src/client
    fi
  '
