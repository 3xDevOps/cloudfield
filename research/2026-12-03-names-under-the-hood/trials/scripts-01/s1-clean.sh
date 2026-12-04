#!/bin/sh
set -u
systemctl stop aether-server
if [ -d /var/lib/cloudfield.aside ] && [ -d /var/lib/cloudfield ]; then ls -la /var/lib/cloudfield; rm -rf /var/lib/cloudfield; fi
if [ -d /var/lib/cloudfield.aside ]; then mv /var/lib/cloudfield.aside /var/lib/cloudfield; fi
rm /var/lib/aether
mv /var/lib/cloudfield /var/lib/aether
chmod 0700 /var/lib/aether
systemctl reset-failed aether-server
systemctl start aether-server
sleep 5
systemctl is-active aether-server
ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key | cut -c1-20
rm /etc/systemd/system/trial-state.service
systemctl daemon-reload
rm /var/lib/trialaether
rm -r /var/lib/trialcloudfield.aside
