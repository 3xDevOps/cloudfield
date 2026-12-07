#!/bin/sh
# Runs in the lead's sandbox. Step 1 of a proof on the test server: saves the
# installed main binaries and commit, launches the sessions W (working), S
# (asleep), C1 and C2 (closed), drives a launch, sleep, wake and close on
# main, times 3 restarts, snapshots status, sessions, database schema and
# journal. With <main-commit>, first builds and installs that commit of
# main (use the branch's merge base, so the update holds only the pull
# request). About 25 minutes. Usage: baseline.sh <outdir> [main-commit]
exec sh "$(dirname "$0")/unit.sh" "${1:?outdir}" baseline ${2:-}
