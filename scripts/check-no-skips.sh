#!/usr/bin/env bash
# Runs the Go tests of the given module directories (default: the music
# stack) with -json and fails when any test was skipped while Docker is
# reachable: an integration test that silently skips proves nothing.
#
# Set DOCKER_HOST to your Docker socket first (and, for a non-default socket,
# TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE to its path inside the container).
set -euo pipefail

if ! docker info >/dev/null 2>&1; then
  echo "Docker is not reachable; integration tests would skip legitimately. Nothing checked." >&2
  exit 0
fi

dirs=("$@")
[ ${#dirs[@]} -gt 0 ] || dirs=(music api-gateway subsonic audio-metadata)
root=$(cd "$(dirname "$0")/.." && pwd)
status=0

for d in "${dirs[@]}"; do
  out=$(mktemp)
  (cd "$root/$d" && go test -json ./...) >"$out" || status=1
  skipped=$(grep '"Action":"skip"' "$out" | grep '"Test":' || true)
  if [ -n "$skipped" ]; then
    echo "skipped tests in $d while Docker is reachable:" >&2
    echo "$skipped" >&2
    status=1
  fi
  rm -f "$out"
done
exit $status
