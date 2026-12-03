#!/bin/sh
# Second measurement queue. Run from the repository root after queue1.sh.
set -u
R=research/2026-11-29-session-cpu
M="python3 $R/scripts/measure.py"
O=$R/measurements/raw

# Half-duty spin: stays under a one-CPU quota, so steal that remains is not
# the quota's doing.
$M duty-50-1 $O -- python3 $R/scripts/duty.py 60 0.05 0.05
$M duty-50-2 $O -- python3 $R/scripts/duty.py 60 0.05 0.05
$M idle-60 $O -- sleep 60

# More runnable threads than CPUs: the same work at GOMAXPROCS 1, 2, 4, 8.
for n in 1 2 4 8; do
  GOMAXPROCS=$n $M store-gomaxprocs-$n $O -- go test -count=1 ./internal/store
  GOMAXPROCS=$n $M coordtransport-gomaxprocs-$n $O -- go test -count=1 ./internal/coordtransport
done
for n in 1 8; do
  rm -rf /tmp/gocache-vet-$n
  GOMAXPROCS=$n GOCACHE=/tmp/gocache-vet-$n $M coldbuild-gomaxprocs-$n $O -- go build ./...
  rm -rf /tmp/gocache-vet-$n
done

# The largest package under the race detector, twice.
NOCHK="-gcflags=modernc.org/sqlite/...=-d=checkptr=0 -gcflags=modernc.org/libc/...=-d=checkptr=0 -gcflags=modernc.org/memory=-d=checkptr=0 -gcflags=modernc.org/mathutil=-d=checkptr=0"
$M scheduler-race-1 $O -- go test -race $NOCHK -count=1 -json -parallel 16 -timeout 90m ./internal/scheduler
$M scheduler-race-2 $O -- go test -race $NOCHK -count=1 -json -parallel 16 -timeout 90m ./internal/scheduler

# Dashboard checks.
cd web
MW="python3 ../$R/scripts/measure.py"
OW=../$O
$MW web-install $OW -- bun install --frozen-lockfile
$MW web-typecheck-1 $OW -- bun run typecheck
$MW web-typecheck-2 $OW -- bun run typecheck
$MW web-build $OW -- bun run build
$MW web-test-1 $OW -- bun run test
cd ..

$M lint-1 $O -- make lint
$M burn-3 $O -- python3 $R/scripts/burn.py 30
echo queue2 done
