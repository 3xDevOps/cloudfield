#!/bin/sh
# A4. Runs in the lead's sandbox: mock-fetch.sh [<agent> <scenario> ...].
# Copies this directory and the A3 mock model and proxy to ~/a4/ on the
# track A machine, runs mock-run.sh there as cf for each agent and scenario
# (default: claude and codex, each contend, cut, rotate), then copies
# ~/a4/out into raw/a4/ here, scrubbed (scrub.sh).
set -eu
here=$(cd "$(dirname "$0")" && pwd)
s=$here/..
raw=$s/../raw/a4
sh "$s/h.sh" 'mkdir -p ~/a4'
for f in "$here"/mock-run.sh "$here"/cut-at-window.sh "$here"/check-login.py "$here"/force-window.py "$s"/a3-mockmodel.py "$s"/a3-oauthproxy.py; do
  sh "$s/h.sh" -c "$f" "/home/cf/a4/$(basename "$f")"
done
if [ $# -eq 0 ]; then set -- claude contend claude cut claude rotate codex contend codex cut codex rotate; fi
while [ $# -ge 2 ]; do
  sh "$s/h.sh" "sh ~/a4/mock-run.sh $1 $2"
  shift 2
done
sh "$s/h.sh" 'cd ~/a4/out && tar czf /tmp/a4-out.tgz .'
rm -rf "$raw"
mkdir -p "$raw"
sh "$s/h.sh" -g /tmp/a4-out.tgz "$raw/out.tgz"
tar xzf "$raw/out.tgz" -C "$raw"
rm "$raw/out.tgz"
sh "$s/scrub.sh" "$raw"
