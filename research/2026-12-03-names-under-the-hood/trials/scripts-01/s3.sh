#!/bin/sh
set -u
mkdir -p /etc/systemd/system/aether-server.service.d
mkdir -p /etc/systemd/system/cloudfield-server.service.d
printf '%s\n' '[Service]' 'Environment=TRIAL_DROPIN_OLD=1' > /etc/systemd/system/aether-server.service.d/trial.conf
printf '%s\n' '[Service]' 'Environment=TRIAL_DROPIN_NEW=1' > /etc/systemd/system/cloudfield-server.service.d/trial.conf
systemctl daemon-reload
systemctl show -p Id,DropInPaths aether-server
systemctl restart aether-server
sleep 3
tr '\0' '\n' < /proc/$(systemctl show -p MainPID --value aether-server)/environ | grep TRIAL_
