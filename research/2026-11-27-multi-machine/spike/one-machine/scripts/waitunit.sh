#!/bin/sh
# Runs in the lead's sandbox. Waits until a systemd unit started by bg.sh on
# the track A machine is no longer active, then prints the end of its log.
# Usage: waitunit.sh <unit> [lines]
here=$(dirname "$0")
unit=$1
while [ "$(sh "$here/h.sh" "systemctl is-active $unit" 2>/dev/null)" = active ]; do sleep 10; done
sh "$here/h.sh" "systemctl show -p Result -p ExecMainStatus $unit; sudo tail -${2:-15} /var/lib/aether/spike/log/$unit.log"
