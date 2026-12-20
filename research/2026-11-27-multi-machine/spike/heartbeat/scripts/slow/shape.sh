#!/bin/sh
# Runs as root on host1 or the primary. Usage: shape.sh <dst|src> <peer-address> <rate-mbit> <delay-ms> <loss-percent> [port]
# Shapes ONLY the traffic matching the filter on eth0: "dst" = packets to <peer>:port (use on host1),
# "src" = packets to <peer> from local port <port> (use on the primary). Everything else goes through
# an unlimited default class. Layout: htb root -> class 1:10 -> tbf (rate limit, segments GSO) -> netem (delay, loss).
set -e
dir=$1; peer=$2; rate=$3; delay=$4; loss=$5; port=${6:-2222}
dev=eth0
case $rate in 100) burst=256k;; 20) burst=64k;; *) burst=32k;; esac
limit=$(( (delay + 100) * rate * 1000 / 12 / 1000 ))
[ "$limit" -lt 50 ] && limit=50
tc qdisc del dev $dev root 2>/dev/null || true
tc qdisc add dev $dev root handle 1: htb default 1
tc class add dev $dev parent 1: classid 1:1 htb rate 10gbit
tc class add dev $dev parent 1: classid 1:10 htb rate 10gbit
tc qdisc add dev $dev parent 1:10 handle 10: tbf rate ${rate}mbit burst $burst limit 1mb
tc qdisc add dev $dev parent 10: handle 20: netem delay ${delay}ms loss ${loss}% limit $limit
if [ "$dir" = dst ]; then m="match ip dport $port 0xffff"; else m="match ip sport $port 0xffff"; fi
tc filter add dev $dev parent 1: protocol ip prio 1 u32 match ip dst $peer/32 $m flowid 1:10
tc qdisc show dev $dev | grep -v fq_codel
