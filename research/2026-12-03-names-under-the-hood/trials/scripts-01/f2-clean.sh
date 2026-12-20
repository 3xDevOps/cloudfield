#!/bin/sh
set -u
. /root/trial/env.sh
systemctl stop aether-server
rm -rf /var/lib/cloudfield.before-restore
rm -rf /var/lib/cloudfield
if [ -L /var/lib/aether ]; then rm /var/lib/aether; fi
if [ -d /var/lib/aether ]; then rm -rf /var/lib/aether; fi
cp -a "$TRIAL/live-copy" /var/lib/aether
rm /var/lib/aether/aether.db
mv /var/lib/aether/cloudfield.db /var/lib/aether/aether.db
cloudfield-server config set data-dir /var/lib/aether > /dev/null
rm /etc/systemd/system/aether-server.service.d/statedir.conf
rmdir /etc/systemd/system/aether-server.service.d
systemctl daemon-reload
systemctl reset-failed aether-server
systemctl start aether-server
sleep 3
echo "clean: server $(systemctl is-active aether-server) key $(ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key | cut -c1-20)"
