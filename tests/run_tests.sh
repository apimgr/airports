#!/usr/bin/env bash
#
# tests/run_tests.sh
# @@License : MIT
# Run the Docker-based basic test tier; full-app and browser tests are explicit.
#
# Usage:
#   ./tests/run_tests.sh
#

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
PROJECT_NAME="$(basename "$REPO_ROOT")"
PROJECT_ORG="$(basename "$(dirname "$REPO_ROOT")")"
INTERNAL_NAME="$(sed -nE 's/^internal_name:[[:space:]]*//p' "$REPO_ROOT/IDEA.md" | head -n1 | tr -d '[:space:]')"
INTERNAL_NAME="${INTERNAL_NAME:-$PROJECT_NAME}"
temp_dir=''

# shellcheck disable=SC2329 # Invoked by the EXIT, INT and TERM traps below.
cleanup() {
  if [[ -n "$temp_dir" && -d "$temp_dir" ]]; then
    rm -rf -- "$temp_dir"
  fi
}
trap cleanup EXIT INT TERM

if command -v docker >/dev/null 2>&1; then
  echo "Docker detected - running the basic tests..."
  if [[ -z "${BINDIR:-}" ]]; then
    temp_root="${TMPDIR:-/tmp}/${PROJECT_ORG}"
    mkdir -p "$temp_root"
    temp_dir="$(mktemp -d "$temp_root/${INTERNAL_NAME}-XXXXXX")"
    chmod 0700 "$temp_dir"
    export BINDIR="$temp_dir/binaries"
  fi
  bash "$SCRIPT_DIR/docker.sh"
  exit 0
fi

echo "ERROR: docker not found: every test script builds with Docker" >&2
echo "Install Docker: https://docker.com/" >&2
exit 69
