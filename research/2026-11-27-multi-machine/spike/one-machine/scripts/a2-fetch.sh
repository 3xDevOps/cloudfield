#!/bin/sh
# Runs in the lead's sandbox. Copies ~cf/spike/a2 from the track A machine
# into raw/a2 beside this directory, scrubbed (scrub.sh), and writes
# raw/a2/summary.txt (a2-summary.py).
set -eu
here=$(cd "$(dirname "$0")" && pwd)
raw=$here/../raw
sh "$here/h.sh" 'cd ~/spike && tar czf /tmp/a2.tgz a2'
sh "$here/h.sh" -g /tmp/a2.tgz /tmp/mm/spike/a2.tgz
rm -rf "$raw/a2"
tar xzf /tmp/mm/spike/a2.tgz -C "$raw"
sh "$here/scrub.sh" "$raw/a2"
gzip -f "$raw/a2/mem.log"
python3 -I "$here/a2-summary.py" "$raw/a2" > "$raw/a2/summary.txt"
cat "$raw/a2/summary.txt"
