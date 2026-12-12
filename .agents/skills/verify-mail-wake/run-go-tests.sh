#!/bin/sh
# Runs mail_wake_test.go.txt against this checkout, uncommitted changes to
# tracked files under internal/ included (new untracked files are not), in a
# throwaway worktree it creates and removes.
# Exits with go test's status.
set -eu

repo=$(git rev-parse --show-toplevel)
skill=$(cd "$(dirname "$0")" && pwd)
parent=$(mktemp -d)
wt="$parent/wt"

trap 'git -C "$repo" worktree remove --force "$wt" 2>/dev/null || true; rm -rf "$parent"' EXIT

git -C "$repo" worktree add --quiet --detach "$wt" HEAD
git -C "$repo" diff HEAD -- internal >"$parent/changes.patch"
git -C "$wt" apply --allow-empty "$parent/changes.patch"
cp "$skill/mail_wake_test.go.txt" "$wt/internal/coord/verify_mail_wake_test.go"

status=0
(cd "$wt" && go test ./internal/coord -run TestVerifyMailWake -count=1 -v "$@") || status=$?
exit "$status"
