#!/bin/sh
# Machine A (the edge under test), as root: $1 is A's private address, $2 the
# network of the load machine's source addresses, such as 10.0.1.0/24.
# Mounts the data disk, raises the limits, writes /etc/edgescale.env. The
# binaries and scripts are copied to /opt/edgescale beforehand.
set -eu
disk=/dev/disk/azure/scsi1/lun0
if ! blkid "$disk" >/dev/null 2>&1; then
	mkfs.ext4 -q "$disk"
fi
mkdir -p /mnt/data
mountpoint -q /mnt/data || mount "$disk" /mnt/data
mkdir -p /mnt/data/edgescale
sysctl -q -w fs.file-max=2097152 fs.nr_open=2097152 net.core.somaxconn=65535 net.ipv4.tcp_max_syn_backlog=65535 \
	net.ipv4.ip_local_port_range="1024 65535" net.ipv4.tcp_tw_reuse=1
printf unused >/etc/edgescale-secret
cat >/etc/edgescale.env <<EOF
EDGE_BIN=/opt/edgescale/aether-edge
HARNESS=/opt/edgescale/edgescale
LISTEN=$1:8080
TRUSTED=$2
DATA_DISK=/mnt/data/edgescale
RSS_GUARD_KB=5767168
EOF
echo "nproc=$(nproc)"
echo "memory_kb=$(awk '/MemTotal/ {print $2}' /proc/meminfo)"
echo "kernel=$(uname -r)"
echo "fs=$(findmnt -n -o FSTYPE,OPTIONS /mnt/data)"
echo "disk_kb=$(df --output=size /mnt/data | tail -1)"
