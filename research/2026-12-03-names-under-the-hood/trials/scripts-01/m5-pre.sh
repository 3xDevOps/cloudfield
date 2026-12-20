#!/bin/sh
# usage: m5-pre.sh <m2|m3> <k>; runs the block to line k, then reboots
set -u
mkdir -p /root/trial/m5-logs
sh "/root/trial/$1.sh" "$2" no no > "/root/trial/m5-logs/$1-$2-pre.log" 2>&1
echo "$1 $2" > /root/trial/m5-logs/current
sync
nohup sh -c 'sleep 2; systemctl reboot' > /dev/null 2>&1 < /dev/null &
echo "rebooting after $1 line $2"
