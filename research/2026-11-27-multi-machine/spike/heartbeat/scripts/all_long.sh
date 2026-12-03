#!/bin/sh
# Runs on host1. Usage: sh all_long.sh <primary-private-address>. TWO and ONE with sustained load (REPEAT=6), 3 runs each.
cd ~/b2
for i in 1 2 3; do
  REPEAT=6 python3 run_case.py two $i $1
  REPEAT=6 python3 run_case.py one $i $1
done
echo done > ~/b2/LONGDONE
