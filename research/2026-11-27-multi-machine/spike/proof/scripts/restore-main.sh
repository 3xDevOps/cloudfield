#!/bin/sh
# Runs in the lead's sandbox. Step 5: on the test server, stops the server,
# puts back the database copy update-to-branch.sh took and the main
# binaries baseline.sh saved, checks the source out at that main commit,
# starts and checks it. Usage: restore-main.sh <outdir>
exec sh "$(dirname "$0")/unit.sh" "${1:?outdir}" restore
