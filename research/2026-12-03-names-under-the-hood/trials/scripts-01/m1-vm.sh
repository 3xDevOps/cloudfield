#!/bin/sh
# M1 on kvm: umount the data disk under a running session VM
set -u
. /root/trial/env.sh
u=aether-vm-$KEY.service
pid=$(systemctl show -p MainPID --value "$u")
echo "unit $(systemctl is-active "$u") pid ${pid:+set}"
su - trial -c "cloudfield ssh $VSID 'tail -n 1 /workspace/tick.log; date +%s' < /dev/null"
echo "== unit namespace before"
nsenter -t "$pid" -m findmnt -R -n -o TARGET,SOURCE,FSTYPE,PROPAGATION /var/lib/aether | head -n 20
findmnt -n -o TARGET,PROPAGATION /var/lib/aether
systemctl stop aether-server
umount /var/lib/aether
echo "umount exit $?"
findmnt -n /var/lib/aether
echo "== mounts of the disk per process (count of mountinfo lines naming it)"
mm=$(lsblk -no MAJ:MIN "$(readlink -f "$DEV")" | tr -d ' ')
for f in /proc/[0-9]*/mountinfo; do c=$(grep -c " $mm " "$f" 2>/dev/null); if [ "${c:-0}" -gt 0 ]; then echo "$(cat "$(dirname "$f")/comm") $c"; fi; done | sort | uniq -c | head
echo "== unit namespace after umount"
nsenter -t "$pid" -m findmnt -R -n -o TARGET,SOURCE,FSTYPE /var/lib/aether | head -n 20
echo "unit $(systemctl is-active "$u")"
sleep 3
mkdir -p /var/lib/cloudfield
mount "$(readlink -f "$DEV")" /var/lib/cloudfield
echo "second mount exit $?"
ls /var/lib/cloudfield | head -n 5
umount /var/lib/cloudfield
rmdir /var/lib/cloudfield
mount /var/lib/aether
echo "mount back exit $?"
systemctl start aether-server
sleep 10
echo "unit $(systemctl is-active "$u")"
su - trial -c "cloudfield ssh $VSID 'tail -n 1 /workspace/tick.log; date +%s; kill -0 \$(cat /tmp/agent.pid) && echo agent-alive' < /dev/null"
su - trial -c "cloudfield sessions $VSID" | grep -E 'status|state|reason'
journalctl -u aether-server --since "-1min" --no-pager -p warning | tail -n 10 | cut -c1-300
