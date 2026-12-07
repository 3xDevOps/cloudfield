#!/bin/sh
# Seventh queue: the pair for test-race-p4-1 on the same evening (the only
# one-package-at-a-time run with the race detector was taken 16 hours
# earlier, with no memory sampler), then five minutes with no check at all,
# to see what the agent program alone uses.
# Run from the repository root while the session stays in its turn.
set -u
R=research/2026-11-29-session-cpu
ROOT=$(pwd)
M="python3 $ROOT/$R/scripts/measure.py"
O=$ROOT/$R/measurements/raw
NOCHK="-gcflags=modernc.org/sqlite/...=-d=checkptr=0 -gcflags=modernc.org/libc/...=-d=checkptr=0 -gcflags=modernc.org/memory=-d=checkptr=0 -gcflags=modernc.org/mathutil=-d=checkptr=0"

$M pre-test-race-2 "$O" -- python3 "$ROOT/$R/scripts/burn.py" 20 >/dev/null
$M test-race-2 "$O" -- go test -race $NOCHK -count=1 -json -parallel 16 -timeout 120m ./... >/dev/null
echo "$(date -u +%H:%M:%SZ) test-race-2 done"
$M agent-only-300 "$O" -- python3 -c "import time; time.sleep(300)" >/dev/null
echo "$(date -u +%H:%M:%SZ) agent-only-300 done"
echo queue7 done
