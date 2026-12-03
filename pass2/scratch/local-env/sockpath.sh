#!/bin/bash
# runs socket-using coordcli tests under TMPDIRs of several lengths, session vars cleared
cd /tmp/wt/local-env
for n in 4 16 32 52; do
  base=/tmp/lead/scratch/local-env/t
  d=$base$(printf 'x%.0s' $(seq 1 $((n - ${#base}))))
  [ $n -le ${#base} ] && d=/tmp
  mkdir -p "$d"
  out=$(env -u AETHER_ENHANCED -u CLOUDFIELD_ENHANCED -u AETHER_HARNESS -u CLOUDFIELD_HARNESS TMPDIR="$d" GOFLAGS=-p=2 go test -count=1 -run 'TestCLI|TestSubagent|TestDevelopmentSkill|TestClaudeWakeAfter|TestMemory' ./internal/coordcli/ 2>&1)
  echo "TMPDIR len=${#d}: fails=$(grep -c '^--- FAIL' <<<"$out") bind_einval=$(grep -c 'invalid argument' <<<"$out") $(grep -m1 'invalid argument' <<<"$out")"
done
