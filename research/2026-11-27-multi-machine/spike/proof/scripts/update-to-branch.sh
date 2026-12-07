#!/bin/sh
# Runs in the lead's sandbox. Step 2: on the test server, fetches <branch>,
# builds server and client, stops the server, copies the database, installs
# the new server (and the client when it differs), times the first start
# and 3 restarts, snapshots. Needs baseline.sh first.
# Usage: update-to-branch.sh <branch> <outdir>
exec sh "$(dirname "$0")/unit.sh" "${2:?outdir}" update "${1:?branch}"
