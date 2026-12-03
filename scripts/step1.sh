#!/bin/sh
# Step 1: start a session and, as its agent, report waiting on the checks of a conflicting PR head.
# usage: step1.sh <run> <helper> <pr-number> <sha> <task>
R=$1 H=$2 N=$3 SHA=$4 TASK=$5
export PATH=$HOME/.bun/bin:$PATH
c() { "$H" cli "$R" -- cloudfield "$@" 2>&1; }
date -u +'# %Y-%m-%dT%H:%M:%SZ'
c session "$TASK" --agent mock
