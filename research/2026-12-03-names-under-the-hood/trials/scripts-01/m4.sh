#!/bin/sh
# usage: m4.sh <keep|remove>; the operator's steps for a var-lib-aether.mount unit, old unit left on disk (disabled) or removed
set -u
. /root/trial/env.sh
systemctl stop aether-server
systemctl stop var-lib-aether.mount
echo "stop mount exit $?"
systemctl disable var-lib-aether.mount
sed 's#Where=/var/lib/aether#Where=/var/lib/cloudfield#' /etc/systemd/system/var-lib-aether.mount > /etc/systemd/system/var-lib-cloudfield.mount
if [ "$1" = remove ]; then rm /etc/systemd/system/var-lib-aether.mount; fi
systemctl daemon-reload
systemctl enable --now var-lib-cloudfield.mount
echo "new mount exit $?"
rmdir /var/lib/aether
echo "rmdir exit $?"
ln -s cloudfield /var/lib/aether
systemctl start aether-server
sleep 6
systemctl list-units --all --no-pager --no-legend 'var-lib-aether.mount' 'var-lib-cloudfield.mount'
echo "aether mount: $(findmnt -n -o SOURCE,FSTYPE /var/lib/aether)"
echo "cloudfield mount: $(findmnt -n -o SOURCE,FSTYPE /var/lib/cloudfield)"
stat -c '%N %F' /var/lib/aether /var/lib/cloudfield
echo "server $(systemctl is-active aether-server)"
ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key | cut -c1-24
sqlite3 -readonly /var/lib/aether/aether.db 'select count(*) from runs'
journalctl -b --since "-1min" --no-pager | grep -i 'var-lib-aether\|var-lib-cloudfield' | tail -n 10 | cut -c1-300
systemctl show -p RequiresMountsFor,After aether-server | cut -c1-300
