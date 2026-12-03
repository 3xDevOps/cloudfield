#!/bin/sh
set -e
W=/tmp/wt/1594-refute
cd $W/internal/guest/home
GOFLAGS=-p=2 go test -c -o /tmp/lead/scratch/1594-refute/fixheld.test .
cd $W
git stash push -q -- internal/guest/home/fs_linux.go
cd internal/guest/home
GOFLAGS=-p=2 go test -c -o /tmp/lead/scratch/1594-refute/oldheld.test .
cd $W
git stash pop -q
for b in oldheld fixheld; do echo "== $b"; sudo /tmp/lead/scratch/1594-refute/$b.test -test.run '^TestScratchHeldOldHandle$' -test.count 3 -test.v 2>&1 | grep -E "fstat|torn|^--- "; done
