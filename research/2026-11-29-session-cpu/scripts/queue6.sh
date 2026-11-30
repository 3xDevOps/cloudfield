#!/bin/sh
# Sixth queue: what review asked for first. `make test` runs with the race
# detector, so -p 4 has to be timed with it; then the checks queue5 did not
# reach (it was stopped after web-test-2 to make room for this order).
# Run from the repository root while the session stays in its turn.
set -u
R=research/2026-11-29-session-cpu
ROOT=$(pwd)
M="python3 $ROOT/$R/scripts/measure.py"
O=$ROOT/$R/measurements/raw
NOCHK="-gcflags=modernc.org/sqlite/...=-d=checkptr=0 -gcflags=modernc.org/libc/...=-d=checkptr=0 -gcflags=modernc.org/memory=-d=checkptr=0 -gcflags=modernc.org/mathutil=-d=checkptr=0"
export PATH="$HOME/.bun/bin:$PATH"

run() {
  label=$1
  shift
  $M "pre-$label" "$O" -- python3 "$ROOT/$R/scripts/burn.py" 20 >/dev/null
  $M "$label" "$O" -- "$@" >/dev/null
  echo "$(date -u +%H:%M:%SZ) $label done"
}

run test-compile-race-2 go test -race $NOCHK -run '^$' ./...
run test-race-p4-1 go test -race $NOCHK -p 4 -count=1 -json -parallel 16 -timeout 120m ./...
run lint-1 make lint
cd web
run web-build-2 bun run build
cd "$ROOT"
for n in 1 8; do
  rm -rf /tmp/gocache-cold-$n
  GOMAXPROCS=$n GOCACHE=/tmp/gocache-cold-$n run coldbuild-gomaxprocs-$n-retake go build ./...
  rm -rf /tmp/gocache-cold-$n
done
run duty-50-3 python3 $ROOT/$R/scripts/duty.py 60 0.05 0.05
echo queue6 done
