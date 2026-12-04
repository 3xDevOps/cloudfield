#!/bin/sh
set -u
systemctl stop burn-system
systemctl stop burn-user
systemctl stop burn-aether
docker rm -f trial-old
docker rm -f trial-new
rm /etc/systemd/system/cloudfield.slice
systemctl daemon-reload
