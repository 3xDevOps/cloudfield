#!/bin/sh
# Runs in the lead's sandbox. Like bg.sh, but the unit runs as user cf with
# a login environment (the linked client, sudo). Log:
# /var/lib/aether/spike/log/<unit>.log. Usage: bgcf.sh <unit> <script> [args]
set -eu
here=$(dirname "$0")
unit=$1; script=$2; shift 2
name=$(basename "$script")
sh "$here/h.sh" -c "$script" "/tmp/spike-$name"
sh "$here/h.sh" "sudo mkdir -p /var/lib/aether/spike/log && sudo systemctl reset-failed $unit 2>/dev/null; sudo systemd-run --quiet --unit=$unit --uid=cf --setenv=HOME=/home/cf --setenv=PATH=/usr/local/bin:/usr/bin:/bin --working-directory=/home/cf --property=KillMode=control-group --property=StandardOutput=file:/var/lib/aether/spike/log/$unit.log --property=StandardError=inherit sh /tmp/spike-$name $*"
echo "started $unit"
