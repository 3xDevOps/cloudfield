#!/bin/bash
# runs coordcli tests in three env variants
cd /tmp/wt/local-env
export GOFLAGS=-p=2
echo "== A: only AETHER_ENHANCED unset (CLOUDFIELD_ENHANCED as session: empty)"
env -u AETHER_ENHANCED go test -count=1 ./internal/coordcli/ 2>&1 | grep -E '^(--- FAIL|ok|FAIL)'
echo "== B: AETHER_ENHANCED unset, CLOUDFIELD_ENHANCED=1"
env -u AETHER_ENHANCED CLOUDFIELD_ENHANCED=1 go test -count=1 ./internal/coordcli/ 2>&1 | grep -E '^(--- FAIL|ok|FAIL)|hook_claude_wake_test'
echo "== C: all AETHER_/CLOUDFIELD_ session vars unset"
env -u AETHER_ENHANCED -u CLOUDFIELD_ENHANCED -u AETHER_HARNESS -u CLOUDFIELD_HARNESS -u AETHER_RUN_ID -u CLOUDFIELD_RUN_ID -u CLOUDFIELD_MANAGED_HOOKS -u CLOUDFIELD_BACKGROUND -u CLOUDFIELD_IDLE_WAKE -u CLOUDFIELD_ROLE_CARD -u CLOUDFIELD_SUBSESSION go test -count=1 ./internal/coordcli/ 2>&1 | grep -E '^(--- FAIL|ok|FAIL)'
