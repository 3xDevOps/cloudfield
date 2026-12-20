#!/bin/sh
# Fifth queue (the session that took over): the unit tests on the one CPU
# with one, four and eight packages at a time, then the dashboard checks and
# lint. Before each measurement a 20 s one-thread spin records how much of
# the vCPU the host was giving at that moment (label pre-<name>).
# Run from the repository root while the session stays in its turn.
set -u
R=research/2026-11-29-session-cpu
ROOT=$(pwd)
M="python3 $ROOT/$R/scripts/measure.py"
O=$ROOT/$R/measurements/raw
export PATH="$HOME/.bun/bin:$PATH"

run() {
  label=$1
  shift
  $M "pre-$label" "$O" -- python3 "$ROOT/$R/scripts/burn.py" 20 >/dev/null
  $M "$label" "$O" -- "$@" >/dev/null
  echo "$(date -u +%H:%M:%SZ) $label done"
}

run test-compile-norace-2 go test -run '^$' ./...
run test-norace-3 go test -count=1 -json -parallel 16 -timeout 60m ./...
run test-norace-p4-1 go test -p 4 -count=1 -json -parallel 16 -timeout 60m ./...
run test-norace-p4-2 go test -p 4 -count=1 -json -parallel 16 -timeout 60m ./...
run test-norace-p8-1 go test -p 8 -count=1 -json -parallel 16 -timeout 60m ./...

cd web
run web-install-2 bun install --frozen-lockfile
run web-typecheck-3 bun run typecheck
run web-test-1 bun run test
run web-test-2 bun run test
run web-build-2 bun run build
cd "$ROOT"

run lint-1 make lint
run lint-2 make lint
echo queue5 done
