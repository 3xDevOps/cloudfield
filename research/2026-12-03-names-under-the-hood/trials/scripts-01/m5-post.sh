#!/bin/sh
# after the boot: state, the server's journal for this boot, the undo block, state again
set -u
. /root/trial/env.sh
read -r v k < /root/trial/m5-logs/current
out=/root/trial/m5-logs/$v-$k-post.log
dev=$(readlink -f "$DEV")
{
state() {
	echo "-- $1"
	echo "aether mount: $(findmnt -n -o SOURCE,FSTYPE /var/lib/aether)"
	echo "cloudfield mount: $(findmnt -n -o SOURCE,FSTYPE /var/lib/cloudfield)"
	stat -c '%N %F' /var/lib/aether /var/lib/cloudfield 2>&1
	echo "server $(systemctl is-active aether-server)"
	systemctl list-units --all --no-pager --no-legend 'var-lib-aether.mount' 'var-lib-cloudfield.mount'
	ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key 2>&1 | cut -c1-24
	sqlite3 -readonly /var/lib/aether/aether.db 'select count(*) from runs' 2>&1
	mkdir -p /mnt/rootview
	mount --bind / /mnt/rootview
	echo "root disk under /var/lib/aether: $(ls -A /mnt/rootview/var/lib/aether 2>&1 | head -n 6 | tr '\n' ' ')"
	umount /mnt/rootview
}
state "after boot ($v line $k)"
journalctl -b -u aether-server --no-pager | head -n 8 | cut -c1-300
journalctl -b --no-pager | grep -i 'var-lib-aether\|var-lib-cloudfield' | head -n 8 | cut -c1-300
echo "undo:"
if [ -L /var/lib/aether ]; then rm /var/lib/aether; fi
if findmnt -n /var/lib/cloudfield >/dev/null; then umount /var/lib/cloudfield; fi
if [ -d /var/lib/cloudfield ]; then rmdir /var/lib/cloudfield; echo "  rmdir cloudfield exit $?"; fi
if [ -f /etc/fstab.before-cloudfield ]; then mv /etc/fstab.before-cloudfield /etc/fstab; fi
mkdir -p /var/lib/aether
if [ "$v" = m2 ]; then mount /var/lib/aether; else mount "$dev" /var/lib/aether; fi
echo "  undo mount exit $?"
systemctl start aether-server
sleep 6
state "after undo"
} > "$out" 2>&1
if [ "$v" = m2 ]; then sh /root/trial/m-prep.sh fstab "m5-$v-$k" >> "$out" 2>&1; else sh /root/trial/m-prep.sh none "m5-$v-$k" >> "$out" 2>&1; fi
echo "post done for $v $k"
