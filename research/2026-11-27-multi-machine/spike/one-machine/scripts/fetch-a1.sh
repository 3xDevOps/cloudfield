#!/bin/sh
# Runs in the lead's sandbox, from anywhere. Copies the A1 results from the
# machine (~cf/spike/a1) into raw/a1 beside this directory and scrubs them
# (scrub.sh). Usage: fetch-a1.sh
set -eu
here=$(cd "$(dirname "$0")" && pwd)
raw=$here/../raw
mkdir -p "$raw"
sh "$here/h.sh" 'sudo cp /var/lib/aether/spike/log/a1-all.log ~/spike/a1/a1-all.log 2>/dev/null; cd ~/spike && tar czf /tmp/a1.tgz a1'
sh "$here/h.sh" -g /tmp/a1.tgz /tmp/mm/spike/a1.tgz
rm -rf "$raw/a1"
tar xzf /tmp/mm/spike/a1.tgz -C "$raw"
sh "$here/scrub.sh" "$raw"
du -sh "$raw/a1"
