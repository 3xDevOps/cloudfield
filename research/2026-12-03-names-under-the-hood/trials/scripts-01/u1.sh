#!/bin/sh
# U1: a released updater (v0.9.0) on layout H, updating to v0.10.0
set -u
systemctl --version | head -n 1
ls -l /usr/local/bin/ | grep -E 'aether|cloudfield' | awk '{print $1, $9, $10, $11}'
sha256sum /usr/local/bin/cloudfield-server | cut -c1-16 > /root/trial/u1-before.sha
cat /root/trial/u1-before.sha
cloudfield-server version 2>&1 | head -n 1
cloudfield-server update --version v0.10.0 2>&1 | tail -n 25
echo "update exit $?"
sleep 5
ls -l /usr/local/bin/ | grep -E 'aether|cloudfield' | awk '{print $1, $9, $10, $11}'
systemctl show -p Id,ActiveState,NRestarts aether-server
readlink /proc/$(systemctl show -p MainPID --value aether-server)/exe
for f in /usr/local/bin/cloudfield-server /usr/local/bin/aether-server /usr/local/bin/*.prev; do [ -e "$f" ] && echo "$(sha256sum "$f" | cut -c1-16) $f"; done
su - trial -c "cloudfield server update --status < /dev/null" 2>&1 | head -n 12
journalctl -u cloudfield-server --since "-3min" --no-pager | grep -i -E 'update|restart|trial|commit|swap' | tail -n 12 | cut -c1-300
