#!/bin/sh
set -u
ln -s aether.slice /etc/systemd/system/cloudfield.slice
systemctl daemon-reload
systemctl show -p Id,Names,CPUWeight,ControlGroup,LoadState cloudfield.slice
systemd-run --unit=trial-in-alias --slice=cloudfield.slice sleep 600
echo "systemd-run exit $?"
cat /proc/$(systemctl show -p MainPID --value trial-in-alias)/cgroup
systemctl show -p Slice trial-in-alias
systemctl status cloudfield.slice --no-pager | head -n 5
