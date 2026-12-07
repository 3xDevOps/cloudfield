#!/bin/sh
# Layout H for the update cases: as the corrected layout-h.sh, but a v0.9.0 install has no cloudfield links to remove
set -eu
systemctl stop aether-server
systemctl disable aether-server
rm -f /etc/systemd/system/cloudfield-server.service
mv /etc/systemd/system/aether-server.service /etc/systemd/system/cloudfield-server.service
ln -s cloudfield-server.service /etc/systemd/system/aether-server.service
mkdir -p /etc/systemd/system/cloudfield-server.service.d
printf '%s\n' '[Service]' 'ExecStart=' 'ExecStart=/usr/local/bin/cloudfield-server serve --config /etc/aether/server.conf' 'StateDirectory=' 'StateDirectory=cloudfield' > /etc/systemd/system/cloudfield-server.service.d/execstart.conf
rm -f /usr/local/bin/cloudfield-server
mv /usr/local/bin/aether-server /usr/local/bin/cloudfield-server
ln -s cloudfield-server /usr/local/bin/aether-server
rm -f /usr/local/bin/cloudfield
mv /usr/local/bin/aether /usr/local/bin/cloudfield
ln -s cloudfield /usr/local/bin/aether
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
mv /var/lib/cloudfield/aether.db /var/lib/cloudfield/cloudfield.db
ln -s cloudfield.db /var/lib/cloudfield/aether.db
cloudfield-server config set data-dir /var/lib/cloudfield
systemctl daemon-reload
systemctl enable cloudfield-server
systemctl start aether-server
sleep 5
systemctl show -p ActiveState,NRestarts,ExecMainStatus cloudfield-server
