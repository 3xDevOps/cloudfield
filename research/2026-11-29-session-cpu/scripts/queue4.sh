#!/bin/sh
# Fourth queue: what queue2 and queue3 did not finish, and the timings that
# spanned a pause of the VM, taken again. Run from the repository root while
# the session stays in its turn. Most important first.
set -u
R=research/2026-11-29-session-cpu
M="python3 $R/scripts/measure.py"
O=$R/measurements/raw
NOCHK="-gcflags=modernc.org/sqlite/...=-d=checkptr=0 -gcflags=modernc.org/libc/...=-d=checkptr=0 -gcflags=modernc.org/memory=-d=checkptr=0 -gcflags=modernc.org/mathutil=-d=checkptr=0"

# The unit tests on the same one CPU with several packages at a time.
$M test-norace-p4-1 $O -- go test -p 4 -count=1 -json -parallel 16 -timeout 60m ./...
$M test-norace-p4-2 $O -- go test -p 4 -count=1 -json -parallel 16 -timeout 60m ./...
$M test-norace-p8-1 $O -- go test -p 8 -count=1 -json -parallel 16 -timeout 60m ./...
$M test-race-p4-1 $O -- go test -race $NOCHK -p 4 -count=1 -json -parallel 16 -timeout 120m ./...

cd web
MW="python3 ../$R/scripts/measure.py"
$MW web-test-2 ../$O -- bun run test
$MW web-build-2 ../$O -- bun run build
cd ..

$M scheduler-race-3 $O -- go test -race $NOCHK -count=1 -json -parallel 16 -timeout 90m ./internal/scheduler
for n in 8 1; do
  rm -rf /tmp/gocache-cold-$n
  GOMAXPROCS=$n GOCACHE=/tmp/gocache-cold-$n $M coldbuild-gomaxprocs-$n-retake $O -- go build ./...
  rm -rf /tmp/gocache-cold-$n
done
$M burn-4 $O -- python3 $R/scripts/burn.py 30
$M lint-1 $O -- make lint
echo queue4 done
