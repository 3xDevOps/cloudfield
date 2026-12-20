#!/bin/sh
# usage: s3-clean.sh <installed|h>
set -u
rm /etc/systemd/system/aether-server.service.d/trial.conf
rm /etc/systemd/system/cloudfield-server.service.d/trial.conf
rmdir /etc/systemd/system/aether-server.service.d
if [ "$1" = installed ]; then rmdir /etc/systemd/system/cloudfield-server.service.d; fi
systemctl daemon-reload
systemctl restart aether-server
