#!/bin/sh
# Runs on host1. Usage: sh all.sh <primary-private-address>. Idle, then TWO and ONE interleaved, 3 runs each.
cd ~/b2
python3 run_case.py idle 1 $1
for i in 1 2 3; do
  python3 run_case.py two $i $1
  python3 run_case.py one $i $1
done
echo done > ~/b2/ALLDONE
