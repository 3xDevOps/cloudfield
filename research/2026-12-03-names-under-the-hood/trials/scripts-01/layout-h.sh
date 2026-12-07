#!/bin/sh
# Layout H as designed, corrected: the drop-in also sets StateDirectory=cloudfield (PR 2's unit text),
# because StateDirectory=aether fails with /var/lib/aether a link (S1).
set -eu
systemctl stop aether-server
systemctl disable aether-server
# corrected: `disable` already removed this link (systemd removes symlinks to the unit in /etc/systemd/system)
rm -f /etc/systemd/system/cloudfield-server.service
mv /etc/systemd/system/aether-server.service /etc/systemd/system/cloudfield-server.service
ln -s cloudfield-server.service /etc/systemd/system/aether-server.service
mkdir -p /etc/systemd/system/cloudfield-server.service.d
printf '%s\n' '[Service]' 'ExecStart=' 'ExecStart=/usr/local/bin/cloudfield-server serve --config /etc/aether/server.conf' 'StateDirectory=' 'StateDirectory=cloudfield' > /etc/systemd/system/cloudfield-server.service.d/execstart.conf
rm /usr/local/bin/cloudfield-server
mv /usr/local/bin/aether-server /usr/local/bin/cloudfield-server
ln -s cloudfield-server /usr/local/bin/aether-server
rm /usr/local/bin/cloudfield
mv /usr/local/bin/aether /usr/local/bin/cloudfield
ln -s cloudfield /usr/local/bin/aether
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
mv /var/lib/cloudfield/aether.db /var/lib/cloudfield/cloudfield.db
ln -s cloudfield.db /var/lib/cloudfield/aether.db
systemctl daemon-reload
systemctl enable cloudfield-server
systemctl start aether-server
sleep 5
systemctl show -p ActiveState,NRestarts,ExecMainStatus cloudfield-server
