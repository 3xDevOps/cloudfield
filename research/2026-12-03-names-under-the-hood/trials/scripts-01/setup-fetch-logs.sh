#!/bin/sh
# usage: fetch.sh <host> <remote dir under /root/trial> <local dir>; copies logs back, addresses removed
set -u
d=/tmp/nuh/trial1/run
ip=$(cat "$d/$1.ip")
o="-i $d/key -o UserKnownHostsFile=$d/known_hosts -o StrictHostKeyChecking=accept-new -o ConnectTimeout=20 -o LogLevel=ERROR"
mkdir -p "$3"
ssh $o "trialadmin@$ip" sudo tar -C /root/trial -cf - "$2" | tar -C "$3" -xf -
grep -rl "$ip" "$3" | while read -r f; do sed -i "s/$ip/<ip>/g" "$f"; done
ls "$3/$2" | head -n 50
