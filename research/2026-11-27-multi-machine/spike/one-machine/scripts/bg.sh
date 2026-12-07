#!/bin/sh
# Runs in the lead's sandbox. Copies a script to the track A machine and
# starts it there as root in a transient systemd unit, so a dropped SSH
# session loses nothing. Output goes to /var/lib/aether/spike/log/<unit>.log
# on the machine. Usage: bg.sh <unit> <script> [args]
set -eu
here=$(dirname "$0")
unit=$1; script=$2; shift 2
name=$(basename "$script")
sh "$here/h.sh" -c "$script" "/tmp/spike-$name"
sh "$here/h.sh" "sudo mkdir -p /var/lib/aether/spike/log && sudo systemctl reset-failed $unit 2>/dev/null; sudo systemd-run --quiet --unit=$unit --property=StandardOutput=file:/var/lib/aether/spike/log/$unit.log --property=StandardError=inherit sh /tmp/spike-$name $*"
echo "started $unit"
