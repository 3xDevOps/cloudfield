#!/bin/sh
set -e
W=/tmp/wt/1594-refute
[ -d $W ] || git -C /workspace worktree add --detach $W origin/main >/dev/null
cd $W
git checkout -q -- go.mod internal/guest/home/fs_linux.go
cp /tmp/wt/1594/internal/guest/home/torn_scratch_linux_test.go internal/guest/home/
printf '\nreplace github.com/hanwen/go-fuse/v2 => /tmp/lead/scratch/1594/go-fuse\n' >> go.mod
cd internal/guest/home
GOFLAGS=-p=2 go test -c -o /tmp/lead/scratch/1594-refute/old.test .
cd $W
git apply --include=internal/guest/home/fs_linux.go /tmp/lead/scratch/1594/prototype-fix.diff
cd internal/guest/home
GOFLAGS=-p=2 go test -c -o /tmp/lead/scratch/1594-refute/fix.test .
echo built
