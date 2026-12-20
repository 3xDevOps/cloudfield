#!/bin/sh
# V1, then V3 and V4; logs in /root/trial/v-logs
set -u
mkdir -p /root/trial/v-logs
cd /root/trial/v-logs
sh /root/trial/v-new.sh v1 > v1.log 2>&1
sh /root/trial/vwait.sh >> v1.log 2>&1
sh /root/trial/v1.sh >> v1.log 2>&1
sh /root/trial/v-clean.sh >> v1.log 2>&1
sh /root/trial/v-new.sh v3 > v3.log 2>&1
sleep 25
sh /root/trial/v3.sh >> v3.log 2>&1
sh /root/trial/v4.sh > v4.log 2>&1
sh /root/trial/v-clean.sh >> v4.log 2>&1
echo ALL-DONE > done
