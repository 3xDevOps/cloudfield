#!/bin/sh
set -u
systemctl show -p Id,Names,FragmentPath,ActiveState,MainPID aether-server
systemctl restart aether-server
echo "restart exit $?"
systemctl show aether-server --property=Restart,RestartForceExitStatus,RestartPreventExitStatus,SuccessExitStatus
echo "show exit $?"
systemctl cat aether-server > /dev/null
echo "cat exit $?"
systemctl cat aether-server | grep '^# /'
systemctl status aether-server --no-pager | head -n 3
systemctl enable aether-server
echo "enable exit $?"
ls -l /etc/systemd/system/multi-user.target.wants/ | grep -i 'server'
sleep 3
readlink /proc/$(systemctl show -p MainPID --value aether-server)/exe
journalctl -u cloudfield-server --since "-2min" --no-pager | grep -i 'unit\|outdated\|link' | tail -n 10
systemctl show -p NRestarts,ActiveState cloudfield-server
