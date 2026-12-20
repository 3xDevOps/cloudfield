#!/bin/sh
set -eu
systemctl stop aether-server
systemctl disable cloudfield-server
rm /var/lib/cloudfield/aether.db
mv /var/lib/cloudfield/cloudfield.db /var/lib/cloudfield/aether.db
rm /var/lib/aether
mv /var/lib/cloudfield /var/lib/aether
rm /usr/local/bin/aether
mv /usr/local/bin/cloudfield /usr/local/bin/aether
ln -s aether /usr/local/bin/cloudfield
rm /usr/local/bin/aether-server
mv /usr/local/bin/cloudfield-server /usr/local/bin/aether-server
ln -s aether-server /usr/local/bin/cloudfield-server
rm /etc/systemd/system/cloudfield-server.service.d/execstart.conf
rmdir /etc/systemd/system/cloudfield-server.service.d
# corrected: `disable cloudfield-server` may already have removed this link
rm -f /etc/systemd/system/aether-server.service
mv /etc/systemd/system/cloudfield-server.service /etc/systemd/system/aether-server.service
ln -s aether-server.service /etc/systemd/system/cloudfield-server.service
systemctl daemon-reload
systemctl enable aether-server
systemctl start aether-server
sleep 5
systemctl show -p ActiveState,NRestarts aether-server
ls -l /usr/local/bin | grep -E 'aether|cloudfield'
ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key | cut -c1-20
