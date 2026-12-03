#!/bin/sh
# Runs ON <primary>. For each VM named, after b6-replay.sh: the files left in
# its home on the primary, how many calls the guest sent again (attempt > 1)
# per method, and a copy of the file service's log into spike-out.
# Usage: b6-logs.sh <vm>...
set -u
d=/var/lib/aether/spike-primary
for v in "$@"; do
  echo "$v: home files: $(sudo ls -A "$d/homes/$v" | tr '\n' ' ')"
  echo "  sent again, by method: $(sudo grep -v '"attempt":"1"' "$d/tunnel/$v.home.sock.log" | grep -o '"method":"[A-Za-z]*"' | sort | uniq -c | tr '\n' ' ')"
  echo "  lines in the log: $(sudo wc -l < "$d/tunnel/$v.home.sock.log")"
  sudo cp "$d/tunnel/$v.home.sock.log" /var/lib/aether/spike-out/
done
