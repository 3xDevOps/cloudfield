#!/bin/sh
cd /tmp/wt/1547r || exit 1
export GOFLAGS=-p=2
timeout 400 go test -race -count=1 -run '^TestRecoveryAttachDoesNotReplaceCloseOwner$' ./internal/scheduler 2>&1 | grep -E 'DATA RACE|^(ok|FAIL|---)|\.go:[0-9]+' | head -40
