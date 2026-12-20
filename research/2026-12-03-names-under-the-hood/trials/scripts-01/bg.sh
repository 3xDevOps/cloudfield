#!/bin/sh
# usage: bg.sh <script> [args]; starts it with nohup on the host
set -u
s=$1
shift
rm -f /root/trial/bg-$s.out
nohup sh "/root/trial/$s" "$@" > "/root/trial/bg-$s.out" 2>&1 < /dev/null &
echo "started $s"
