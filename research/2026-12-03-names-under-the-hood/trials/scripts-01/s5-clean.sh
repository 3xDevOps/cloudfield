#!/bin/sh
set -u
systemctl stop trial-in-alias
rm /etc/systemd/system/cloudfield.slice
systemctl daemon-reload
