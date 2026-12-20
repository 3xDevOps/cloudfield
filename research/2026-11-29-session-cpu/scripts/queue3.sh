#!/bin/sh
# Third queue: the unit tests again on the same one CPU, with several packages
# at a time. On one CPU `go test` runs one package at a time (-p defaults to
# GOMAXPROCS); most of that run was waiting, not computing.
set -u
R=research/2026-11-29-session-cpu
M="python3 $R/scripts/measure.py"
O=$R/measurements/raw
until grep -q "queue2 done" /tmp/queue2.out 2>/dev/null; do sleep 20; done
$M test-norace-p4-1 $O -- go test -p 4 -count=1 -json -parallel 16 -timeout 60m ./...
$M test-norace-p4-2 $O -- go test -p 4 -count=1 -json -parallel 16 -timeout 60m ./...
$M test-norace-p8-1 $O -- go test -p 8 -count=1 -json -parallel 16 -timeout 60m ./...
NOCHK="-gcflags=modernc.org/sqlite/...=-d=checkptr=0 -gcflags=modernc.org/libc/...=-d=checkptr=0 -gcflags=modernc.org/memory=-d=checkptr=0 -gcflags=modernc.org/mathutil=-d=checkptr=0"
$M test-race-p4-1 $O -- go test -race $NOCHK -p 4 -count=1 -json -parallel 16 -timeout 120m ./...
$M burn-4 $O -- python3 $R/scripts/burn.py 30
echo queue3 done
