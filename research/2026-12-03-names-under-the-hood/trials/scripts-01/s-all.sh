#!/bin/sh
# S1, its cleanup, then the fork's batch1 (S3-S7, P1, F1 on the installed layout) and batch2 (layout H, S2-S4)
set -u
mkdir -p /root/trial/s-logs
cd /root/trial/s-logs
sh /root/trial/s1.sh > s1.log 2>&1
sh /root/trial/s1-clean.sh > s1-clean.log 2>&1
sh /root/trial/s-batch1.sh > batch1.log 2>&1
sh /root/trial/s-batch2.sh > batch2.log 2>&1
echo ALL-DONE > done
