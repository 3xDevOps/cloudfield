#!/bin/bash
# Stands in for a detached `git maintenance run --auto` child: it creates
# objects/maintenance.lock and removes it shortly after, in a loop, while
# clones --local of the repo run. Shows the clone error is exactly #1598's.
# usage: plant.sh <workdir> <iterations>
set -u
W=$1; N=$2
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null HOME=/tmp LC_ALL=C
rm -rf "$W"; mkdir -p "$W"
git init -q --bare "$W/ws.git"
git init -q "$W/src"
git -C "$W/src" -c user.name=t -c user.email=t@e commit -q --allow-empty -m base
git -C "$W/ws.git" fetch -q "$W/src" +HEAD:refs/heads/main
(
  python3 -I /tmp/lead/scratch/1598/toggle.py "$W/ws.git/objects/maintenance.lock" "$W/stop"; while false; do
    : > "$W/ws.git/objects/maintenance.lock"
    rm -f "$W/ws.git/objects/maintenance.lock"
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
