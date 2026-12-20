#!/bin/sh
# usage: m-reset.sh <label>; back to the start state, moving anything a start left on the root disk to /root/trial/left-<label>
set -u
. /root/trial/env.sh
systemctl stop aether-server
if [ -L /var/lib/aether ]; then rm /var/lib/aether; fi
if findmnt -n /var/lib/cloudfield >/dev/null; then umount /var/lib/cloudfield; fi
while findmnt -n /var/lib/aether >/dev/null; do umount /var/lib/aether || break; done
if [ -d /var/lib/cloudfield ] && [ -n "$(ls -A /var/lib/cloudfield)" ]; then mkdir -p "/root/trial/left-$1"; mv /var/lib/cloudfield "/root/trial/left-$1/cloudfield"; fi
if [ -d /var/lib/cloudfield ]; then rmdir /var/lib/cloudfield; fi
if [ -d /var/lib/aether ] && [ -n "$(ls -A /var/lib/aether)" ]; then mkdir -p "/root/trial/left-$1"; mv /var/lib/aether "/root/trial/left-$1/aether"; fi
if [ -f /etc/fstab.before-cloudfield ]; then mv /etc/fstab.before-cloudfield /etc/fstab; fi
systemctl daemon-reload
mkdir -p /var/lib/aether
mount /var/lib/aether
systemctl start aether-server
sleep 4
echo "reset $1: $(findmnt -n -o SOURCE /var/lib/aether) server $(systemctl is-active aether-server) $(ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key | cut -c1-24) runs $(sqlite3 -readonly /var/lib/aether/aether.db 'select count(*) from runs')"
ls -A "/root/trial/left-$1" 2>/dev/null | sed 's/^/  left: /'
