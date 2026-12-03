#!/bin/bash
cd /tmp/wt/1547
export GOFLAGS=-p=2
go test -race -count=${COUNT:-3} -run "${RUN}" ./internal/scheduler 2>&1 | grep -E 'DATA RACE|^(ok|FAIL|---)|machine.go|sleep_vm.go|_test.go:[0-9]+ \+|Test[A-Za-z]+\(\)' | sort | uniq -c | head -40
