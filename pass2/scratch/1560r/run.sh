#!/bin/bash
set -e
wt=/tmp/wt/1560r
[ -d $wt ] || git -C /workspace worktree add --detach $wt origin/main >/dev/null
cd $wt
git checkout -q -- .
git apply /tmp/lead/scratch/1560/fix.diff
export GOFLAGS=-p=2
R='TestControlExpandedFrameAdmission$|TestControlExpandedAdmissionSpansDispatch$|TestControlExpandedAdmissionSpansBlockedResponse$'
echo "== fixed test, main product"
go test -count=3 -run "$R" ./internal/sshd 2>&1 | tail -5
echo "== fixed test, mutation A"
sed -i 's/^\tinput.readDone()$/\tinput.readDone()\n\tinput.releaseSlot()/' internal/sshd/control.go
git diff --stat internal/sshd/control.go
go test -count=2 -run 'TestControlExpandedAdmissionSpansDispatch$|TestControlExpandedAdmissionSpansBlockedResponse$' ./internal/sshd 2>&1 | grep -E "controlsecurity_test|^(ok|FAIL|---)" | head -20
git checkout -q -- .
