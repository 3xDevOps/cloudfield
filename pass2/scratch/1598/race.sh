#!/bin/bash
# Reproduces "failed to create link .../objects/maintenance.lock" by
# cloning --local a bare repo while another process runs git fetch into it
# (the shape of publishRunBranch, checkout.go:456) and so auto maintenance.
# usage: race.sh <workdir> <iterations>
set -u
W=$1; N=$2
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null HOME=/tmp LC_ALL=C
rm -rf "$W"; mkdir -p "$W"
git init -q --bare "$W/ws.git"
git init -q "$W/src"
git -C "$W/src" -c user.name=t -c user.email=t@e commit -q --allow-empty -m base
git -C "$W/ws.git" fetch -q "$W/src" +HEAD:refs/heads/main
# trace one fetch to show it runs maintenance
GIT_TRACE2_EVENT="$W/trace.json" git -C "$W/ws.git" fetch -q "$W/src" +HEAD:refs/heads/traced
grep -o '"argv":\["git","maintenance"[^]]*\]' "$W/trace.json" | head -2
(
  i=0
  while [ ! -e "$W/stop" ]; do
    i=$((i+1))
    git -C "$W/src" -c user.name=t -c user.email=t@e commit -q --allow-empty -m "c$i"
    git -C "$W/ws.git" fetch -q "$W/src" "+HEAD:refs/heads/run-$i"
  done
) &
fail=0
for i in $(seq 1 "$N"); do
  if ! out=$(git clone -q --local --no-checkout "$W/ws.git" "$W/co-$i" 2>&1); then
    fail=$((fail+1))
    [ $fail -le 2 ] && echo "$out"
  fi
  rm -rf "$W/co-$i"
done
touch "$W/stop"; wait
echo "clones=$N failed=$fail"
