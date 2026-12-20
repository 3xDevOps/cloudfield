#!/bin/sh
# Runs ON the track A machine as user cf (h.sh -u a1-abort.sh <unit> <run dir>).
# Stops a spike unit, thaws aether.slice and kills the sessions whose ids
# the run directory holds (id.* or ids.txt), so the machine is left as the
# lock rule wants. Moves the run directory aside to <dir>.aborted.
set -u
sudo systemctl stop "$1"
echo 0 | sudo tee /sys/fs/cgroup/aether.slice/cgroup.freeze >/dev/null
cat /sys/fs/cgroup/aether.slice/cgroup.freeze
for id in $(cat "$2"/id.* "$2"/ids.txt 2>/dev/null | sort -u); do cloudfield kill "$id"; done
rm -rf "$2.aborted"
mv "$2" "$2.aborted"
