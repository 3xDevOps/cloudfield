#!/bin/sh
# U1 then U2 (a) and (b) on a v0.9.0 host after layout H; log in /root/trial/u-logs
set -u
mkdir -p /root/trial/u-logs
cd /root/trial/u-logs
sh /root/trial/as-trial.sh setup-client.sh tick > client.log 2>&1
sh /root/trial/layout-h-u.sh > layout-h.log 2>&1
echo "layout-h exit $?" >> layout-h.log
sh /root/trial/u1.sh > u1.log 2>&1
sh /root/trial/u2.sh a > u2a.log 2>&1
sh /root/trial/u2.sh b > u2b.log 2>&1
echo ALL-DONE > done
