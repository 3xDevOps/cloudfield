#!/bin/sh
set -u
sed 's/Aether session containers/Cloudfield session containers/' /etc/systemd/system/aether.slice > /etc/systemd/system/cloudfield.slice
systemctl daemon-reload
docker info --format '{{.CgroupDriver}}'
docker run -d --name trial-old --cgroup-parent=aether.slice busybox:1.36 sleep 100000
docker run -d --name trial-new --cgroup-parent=cloudfield.slice busybox:1.36 sleep 100000
docker inspect -f '{{.Name}} {{.HostConfig.CgroupParent}}' trial-old trial-new
cat /proc/$(docker inspect -f '{{.State.Pid}}' trial-old)/cgroup
cat /proc/$(docker inspect -f '{{.State.Pid}}' trial-new)/cgroup
systemctl show -p CPUWeight,IOWeight aether.slice cloudfield.slice system.slice user.slice
for s in aether cloudfield system user; do echo "$s $(cat /sys/fs/cgroup/$s.slice/cpu.weight)"; done
for s in system user aether cloudfield; do systemd-run --unit=burn-$s --slice=$s.slice taskset -c 0 sh -c 'while :; do :; done'; done
sleep 10
for s in system user aether cloudfield; do echo "$s $(systemctl show -p CPUUsageNSec --value burn-$s)"; done > /root/trial/s6-t0
sleep 60
for s in system user aether cloudfield; do echo "$s $(systemctl show -p CPUUsageNSec --value burn-$s)"; done > /root/trial/s6-t1
systemctl stop burn-cloudfield
sleep 10
for s in system user aether; do echo "$s $(systemctl show -p CPUUsageNSec --value burn-$s)"; done > /root/trial/s6-t2
sleep 60
for s in system user aether; do echo "$s $(systemctl show -p CPUUsageNSec --value burn-$s)"; done > /root/trial/s6-t3
echo "-- both session slices busy (t1-t0)"
join /root/trial/s6-t0 /root/trial/s6-t1 | awk '{d[$1]=$3-$2; t+=$3-$2} END {for (k in d) printf "%s %.3f\n", k, d[k]/t}'
echo "-- only aether.slice busy (t3-t2)"
join /root/trial/s6-t2 /root/trial/s6-t3 | awk '{d[$1]=$3-$2; t+=$3-$2} END {for (k in d) printf "%s %.3f\n", k, d[k]/t}'
