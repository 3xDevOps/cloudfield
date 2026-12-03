#!/bin/sh
# usage: run.sh <count> [extra go test flags]
set -e
cd /tmp/wt/1594/internal/guest/home
GOFLAGS=-p=2 go test -c -o /tmp/lead/scratch/1594/home.test . >/dev/null
count=$1
shift
sudo /tmp/lead/scratch/1594/home.test -test.run '^TestScratchTornLogin$' -test.count "$count" -test.v "$@" 2>&1 | grep -E "torn|reads=|^(--- |ok|FAIL|PASS)" | tail -40
