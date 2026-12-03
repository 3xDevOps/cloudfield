#!/bin/sh
# A1, every run in order. Runs ON the track A machine as user cf, with
# a1-run.sh copied to /tmp/spike-a1-run.sh (bgcf.sh does both when started
# as: bgcf.sh a1-all a1-all.sh). About 70 minutes. Results: ~/spike/a1/<label>/.
set -u
run() { echo "$(date -Is) start $*"; sh /tmp/spike-a1-run.sh "$@" > "/tmp/a1-$1.out" 2>&1; echo "$(date -Is) end $1"; sleep 5; }
run baseline none 0
run unit-30 unit 30
run unit-60 unit 60
run unit-300 unit 300
run slice-30 slice 30
run slice-60 slice 60
run slice-300 slice 300
run R-slice-300 slice 300 restart
run R-unit-300 unit 300 restart
run C-restart none 0 restart
echo ALL-DONE
