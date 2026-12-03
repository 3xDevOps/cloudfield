#!/bin/sh
# Runs in the lead's sandbox. Step 3: on the test server, checks W still
# works, wakes S, reopens C1, then a new launch, sleep (about 6 minutes),
# wake and close; snapshots and keeps the journal since the update.
# Needs update-to-branch.sh first. Usage: drive.sh <outdir>
exec sh "$(dirname "$0")/unit.sh" "${1:?outdir}" drive branch-drive
