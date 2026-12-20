#!/bin/sh
set -u
. /root/trial/env.sh
DEV=$(readlink -f "$DEV")
# corrected: pick the running session's container by name (a closed session's paused container may come first)
ctr=$(docker ps -q --filter "name=aether-run-$1")
echo "session container: $(docker inspect -f '{{.HostConfig.Runtime}}' "$ctr")"
echo "tick before $(docker exec "$ctr" tail -n 1 /workspace/tick.log) now $(date +%s)"
systemctl stop aether-server
umount /var/lib/aether
echo "umount exit $?"
findmnt -n /var/lib/aether
echo "findmnt exit $? (1 = nothing mounted at /var/lib/aether)"
echo "mountinfo files that still name the device:"
grep -c "$(lsblk -no MAJ:MIN "$DEV" | tr -d ' ')" /proc/*/mountinfo 2>/dev/null | grep -v ':0$' | wc -l
ls -A /var/lib/aether | head -n 3
docker exec "$ctr" tail -n 1 /workspace/tick.log
sleep 3
echo "tick while unmounted $(docker exec "$ctr" tail -n 1 /workspace/tick.log) now $(date +%s)"
mkdir -p /var/lib/cloudfield
mount "$DEV" /var/lib/cloudfield
echo "second mount exit $?"
tail -n 1 /var/lib/cloudfield/checkouts/*/tick.log 2>/dev/null | tail -n 2
echo "now $(date +%s)"
umount /var/lib/cloudfield
rmdir /var/lib/cloudfield
mount "$DEV" /var/lib/aether
echo "remount exit $?"
systemctl start aether-server
sleep 10
systemctl is-active aether-server
echo "tick after $(docker exec "$ctr" tail -n 1 /workspace/tick.log) now $(date +%s)"
su - trial -c "cloudfield sessions" | head -n 4
