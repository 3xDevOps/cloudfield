#!/bin/bash
# Runs the #1568 scratch cases: a slow relay measurement, and a re-enroll
# after the server left the refusing relay.
set -u
cd /tmp/wt/relay
export GOFLAGS=-p=2
go test -c -o /tmp/lead/scratch/relay/edgetest.test ./internal/edge/edgetest || exit 1
cd /tmp/lead/scratch/relay
T='^TestRegionalRelayThatRefusesConnections$'
echo "== baseline"
./edgetest.test -test.run "$T" -test.count 2 > base.log 2>&1
echo "exit $?"; grep -E '^(---|FAIL|PASS)|carry_test|regional_test' base.log | head
echo "== slow relay measurement"
SCRATCH_SLOW_RELAY=1 ./edgetest.test -test.run "$T" -test.count 1 > slow.log 2>&1
echo "exit $?"; grep -E '^(---|FAIL|PASS)|carry_test|regional_test|regional relay chosen' slow.log | head
echo "== re-enroll"
SCRATCH_REENROLL=1 ./edgetest.test -test.run "$T" -test.count 2 > reenroll.log 2>&1
echo "exit $?"; grep -E '^(---|FAIL|PASS)|carry_test|regional relay chosen' reenroll.log | head -20
