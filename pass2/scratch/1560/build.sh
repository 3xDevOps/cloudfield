#!/bin/bash
# usage: build.sh <name> [-race]
set -e
cd /tmp/wt/1560
GOFLAGS=-p=2 go test -c $2 -o /tmp/lead/scratch/1560/$1.test ./internal/sshd
