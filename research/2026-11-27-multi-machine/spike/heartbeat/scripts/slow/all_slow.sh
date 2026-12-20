#!/bin/sh
# Runs on host1 as cf, in ~/b2 (with run_slow.py, hb.py, shape.sh, unshape.sh copied there). Needs the primary's second sshd on 2222.
# Usage: sh all_slow.sh <primary-private-address>
# Per profile: shape both directions (the primary through ssh on port 22, only to run tc), IDLE, then ONE and TWO twice each.
A=$1
cd ~/b2
K="-i $HOME/b2/key -o UserKnownHostsFile=$HOME/b2/known_hosts -o BatchMode=yes"
HOSTIP=$(ip -4 -o addr show dev eth0 | awk '{print $4}' | cut -d/ -f1)
date -u +%Y-%m-%dT%H:%M:%SZ > ~/b2/slow-start
for p in "a 100 10 0" "b 20 20 0" "c 5 50 1"; do
  set -- $p
  prof=$1; rate=$2; delay=$3; loss=$4
  date -u +"%Y-%m-%dT%H:%M:%SZ profile $prof start" >> ~/b2/slow-progress
  sudo sh shape.sh dst $A $rate $delay $loss > ~/b2/raw/slow/tc-$prof-host.txt 2>&1
  ssh $K cf@$A "sudo sh -s -- src $HOSTIP $rate $delay $loss" < shape.sh > ~/b2/raw/slow/tc-$prof-primary.txt 2>&1
  python3 run_slow.py $prof idle 1 $A 2222 $rate
  for i in 1 2; do
    python3 run_slow.py $prof one $i $A 2222 $rate
    python3 run_slow.py $prof two $i $A 2222 $rate
  done
  sudo sh unshape.sh > /dev/null 2>&1
  ssh $K cf@$A "sudo sh -s" < unshape.sh > /dev/null 2>&1
  date -u +"%Y-%m-%dT%H:%M:%SZ profile $prof done" >> ~/b2/slow-progress
done
echo done > ~/b2/SLOWDONE
