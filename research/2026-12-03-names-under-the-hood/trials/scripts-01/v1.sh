#!/bin/sh
# V1: a saved VM, the data directory moved and linked, data-dir unchanged
set -u
. /root/trial/env.sh
systemctl stop aether-server
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
systemctl start aether-server
sleep 10
sh /root/trial/vcheck.sh
u=aether-vm-$KEY.service
systemctl show -p ActiveState,TemporaryFileSystem,BindPaths "$u" | tr ' ' '\n' | grep -E 'ActiveState|TemporaryFileSystem|^-/var|BindPaths' | cut -c1-160 | head -n 12
pid=$(systemctl show -p MainPID --value "$u")
if [ "${pid:-0}" != 0 ]; then nsenter -t "$pid" -m ls -la /var/lib/aether /var/lib/cloudfield 2>&1 | head -n 12; fi
journalctl -u aether-server --since "-3min" --no-pager | grep -i -E 'restore|vm runtime|from its disk|error|warn' | tail -n 12 | cut -c1-400
