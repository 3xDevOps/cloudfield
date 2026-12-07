#!/bin/sh
# Builds the harness and runs every measurement. Raw output goes to out/.
# Local only: every process listens on and dials loopback addresses.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
sh "$here/build.sh"
mkdir -p "$here/out"
sh "$here/batch-disk.sh" &
sh "$here/batch-cpu.sh" &
wait
sh "$here/after.sh"
sh "$here/storms.sh"
sh "$here/storms2.sh"
sh "$here/profile-setup.sh"
sh "$here/verify-quick.sh"
sh "$here/verify-spot.sh"
sh "$here/verify-storms.sh"
sh "$here/verify-storms2.sh"
sh "$here/verify-logcounts.sh"
python3 -I "$here/plan.py" >"$here/out/verify/signin-plan.txt"
python3 -I "$here/summarize.py" >"$here/out/summary.txt"
python3 -I "$here/stormsummary.py" >"$here/out/storm-summary.txt"
python3 -I "$here/stormsummary.py" "$here/out/verify" >"$here/out/verify/storm-summary.txt"
python3 -I "$here/steal.py" >"$here/out/steal.txt"
