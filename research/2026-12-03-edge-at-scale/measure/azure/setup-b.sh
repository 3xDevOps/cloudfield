#!/bin/sh
# Machine B (the load), as root: $1 is the first of $2 consecutive secondary
# private addresses to put on the network interface, such as 10.0.1.20 128. The
# same addresses must be assigned to the interface in the cloud's network
# configuration, or the network drops their packets.
set -eu
sysctl -q -w fs.file-max=2097152 fs.nr_open=2097152 net.core.somaxconn=65535 net.ipv4.ip_local_port_range="1024 65535" net.ipv4.tcp_tw_reuse=1
dev=$(ip -o -4 route show default | awk '{print $5}')
prefix=${1%.*}
first=${1##*.}
i=0
while [ $i -lt "$2" ]; do
	ip addr add "$prefix.$((first + i))/24" dev "$dev" 2>/dev/null || true
	i=$((i + 1))
done
echo "nproc=$(nproc)"
echo "memory_kb=$(awk '/MemTotal/ {print $2}' /proc/meminfo)"
echo "kernel=$(uname -r)"
echo "addresses=$(ip -o -4 addr show dev "$dev" | wc -l)"
