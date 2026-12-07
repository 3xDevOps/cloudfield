#!/bin/sh
# The matched run of the plan's phase 0.3: the same checks in sessions with
# 1, 2 and 4 CPUs, started at the same time on the same commit.
#
# usage: sh research/2026-11-29-session-cpu/scripts/trial.sh <out-dir> [reverse]
#
# Run from the repository root, in each session, while the session stays in
# its turn. <out-dir> is outside the repository (for example /tmp/trial-2cpu).
# The second pass uses `reverse` so the order is not the same in every
# session. About an hour at one CPU by the timings in measurements/.
# A 20 s one-thread spin before each check records what the host was giving.
set -u
OUT=$1
ORDER=${2:-forward}
R=research/2026-11-29-session-cpu
ROOT=$(pwd)
M="python3 $ROOT/$R/scripts/measure.py"
NOCHK="-gcflags=modernc.org/sqlite/...=-d=checkptr=0 -gcflags=modernc.org/libc/...=-d=checkptr=0 -gcflags=modernc.org/memory=-d=checkptr=0 -gcflags=modernc.org/mathutil=-d=checkptr=0"
export PATH="$HOME/.bun/bin:$PATH"
mkdir -p "$OUT"
nproc > "$OUT/nproc.txt"
git rev-parse HEAD > "$OUT/commit.txt"

run() {
  label=$1
  shift
  $M "pre-$label" "$OUT" -- python3 "$ROOT/$R/scripts/burn.py" 20 >/dev/null
  $M "$label" "$OUT" -- "$@" >/dev/null
  echo "$(date -u +%H:%M:%SZ) $label done"
}

# Same cache state everywhere: every session compiles from an empty cache
# of its own.
export GOCACHE="$OUT/gocache"
rm -rf "$GOCACHE"

compile() { run compile go test -run '^$' ./...; }
gotest() { run go-test go test -count=1 -json -parallel 16 -timeout 60m ./...; }
gotest4() { run go-test-p4 go test -p 4 -count=1 -json -parallel 16 -timeout 60m ./...; }
race() { run race-scheduler go test -race $NOCHK -count=1 -json -parallel 16 -timeout 90m ./internal/scheduler; }
web() {
  cd "$ROOT/web"
  run web-install bun install --frozen-lockfile
  run web-typecheck bun run typecheck
  run web-test bun run test
  cd "$ROOT"
}

compile
if [ "$ORDER" = reverse ]; then
  web
  race
  gotest4
  gotest
else
  gotest
  gotest4
  race
  web
fi
rm -rf "$GOCACHE"
echo trial done
