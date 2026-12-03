#!/bin/sh
# A3. Runs in the lead's sandbox, from anywhere: a3-run.sh <claude|codex|opencode|all>.
# Copies the mock model and the OAuth proxy to ~/a3/ on the track A machine,
# clears that agent's scratch state (a3-reset.sh), runs a3-trace.sh there as
# cf, then fetches ~/a3/out into raw/a3/<agent>/ here and writes
# raw/a3/<agent>/summary-<step>.txt with a3-summarize.py.
# Needs a3-install.sh to have run once.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
raw=$here/../raw/a3
a=$1
sh "$here/h.sh" -c "$here/a3-mockmodel.py" /home/cf/a3/mockmodel.py
sh "$here/h.sh" -c "$here/a3-oauthproxy.py" /home/cf/a3/oauthproxy.py
for x in $( [ "$a" = all ] && echo claude codex opencode || echo "$a"); do sh "$here/h.sh" -u "$here/a3-reset.sh" "$x" > /dev/null; done
sh "$here/h.sh" -u "$here/a3-trace.sh" "$a"
pid=$(sh "$here/h.sh" "ss -ltnp 'sport = :18081' | sed -n 's/.*pid=\([0-9]*\).*/\1/p' | head -1")
[ -n "$pid" ] && sh "$here/h.sh" "kill $pid"
sh "$here/h.sh" 'cd ~/a3/out && tar czf /tmp/a3-out.tgz .'
rm -rf "$raw/$a"
mkdir -p "$raw/$a"
sh "$here/h.sh" -g /tmp/a3-out.tgz "$raw/$a/out.tgz"
tar xzf "$raw/$a/out.tgz" -C "$raw/$a"
rm "$raw/$a/out.tgz"
for t in "$raw/$a"/*.strace; do
  s=$(basename "$t" .strace)
  ag=$(case $s in c*) echo claude ;; x*) echo codex ;; o*) echo opencode ;; esac)
  python3 -I "$here/a3-summarize.py" "$t" "/home/cf/a3/home-$ag" > "$raw/$a/summary-$s.txt"
done
sh "$here/scrub.sh" "$raw/$a"
gzip -f "$raw/$a"/*.strace
cat "$raw/$a/steps.log"
