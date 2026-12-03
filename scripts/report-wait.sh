#!/bin/sh
# As the session's agent (mock agent `run:` prompt): report waiting on a PR head's checks.
# usage: report-wait.sh <run> <helper> <session> <pr-number> <sha>
R=$1 H=$2 S=$3 N=$4 SHA=$5
export PATH=$HOME/.bun/bin:$PATH
date -u +'# %Y-%m-%dT%H:%M:%SZ'
"$H" cli "$R" -- cloudfield message "$S" "run: cloudfield-internal report --outcome waiting --for ci --until 'pr:acme/app#$N:checks@$SHA' --summary 'Waiting for CI on acme/app#$N'" 2>&1
sleep 12
"$H" cli "$R" -- cloudfield logs "$S" --limit 2 2>&1
"$H" cli "$R" -- cloudfield sessions "$S" 2>&1
