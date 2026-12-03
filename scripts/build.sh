#!/bin/sh
# Builds dist/ in one worktree with the dashboard embedded, then installs the helper copy.
set -e
wt=$1
export PATH=$HOME/.bun/bin:$PATH GOTOOLCHAIN=go1.26.11 GOFLAGS=-p=4 GOTELEMETRY=off
cd "$wt"
git -C /workspace archive origin/skills/verify-cloudfield .agents/skills/verify-cloudfield | tar -x -C "$wt"
(cd web && bun install --frozen-lockfile >/dev/null)
env $(env | grep -o '^AETHER[A-Z_]*' | sed 's/^/-u /') make build
dist/aether version
