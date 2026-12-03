#!/bin/bash
# Builds the edgetest binary from the scratch worktree and runs the
# regional relay test with and without SCRATCH_STALL.
set -u
cd /tmp/wt/relay
export GOFLAGS=-p=2
go test -c -o /tmp/lead/scratch/relay/edgetest.test ./internal/edge/edgetest || exit 1
cd /tmp/lead/scratch/relay
echo "== without stall"
./edgetest.test -test.run '^TestRegionalRelayThatRefusesConnections$' -test.count 2 > nostall.log 2>&1
echo "exit $?"; grep -E '^(---|ok|FAIL|PASS)|carry_test' nostall.log | head
echo "== with stall"
SCRATCH_STALL=1 ./edgetest.test -test.run '^TestRegionalRelayThatRefusesConnections$' -test.count 2 > stall.log 2>&1
echo "exit $?"; grep -E '^(---|ok|FAIL|PASS)|carry_test|invitation accepted' stall.log | head
