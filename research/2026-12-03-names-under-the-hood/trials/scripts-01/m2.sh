#!/bin/sh
# usage: m2.sh <k> <early: yes|no> <undo: yes|no>
set -u
. /root/trial/env.sh
k=$1
early=$2
undo=$3
state() {
	echo "-- $1"
	echo "aether mount: $(findmnt -n -o SOURCE,FSTYPE /var/lib/aether)"
	echo "cloudfield mount: $(findmnt -n -o SOURCE,FSTYPE /var/lib/cloudfield)"
	stat -c '%N %F' /var/lib/aether /var/lib/cloudfield 2>&1
	ls -A /var/lib/aether/ 2>&1 | head -n 5 | tr '\n' ' '; echo
	echo "server $(systemctl is-active aether-server)"
	systemctl list-units --all --no-pager --no-legend 'var-lib-*.mount'
	ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key 2>&1 | cut -c1-24
	sqlite3 -readonly /var/lib/aether/aether.db 'select count(*) from runs' 2>&1
	echo "server pid data dir: $(readlink /proc/$(systemctl show -p MainPID --value aether-server)/cwd 2>/dev/null) db fd: $(ls -l /proc/$(systemctl show -p MainPID --value aether-server)/fd 2>/dev/null | grep -o '/[^ ]*aether.db$' | head -n 1)"
	mkdir -p /mnt/rootview
	mount --bind / /mnt/rootview
	echo "root disk under /var/lib/aether: $(ls -A /mnt/rootview/var/lib/aether 2>&1 | head -n 6 | tr '\n' ' ')"
	echo "root disk under /var/lib/cloudfield: $(ls -A /mnt/rootview/var/lib/cloudfield 2>&1 | head -n 6 | tr '\n' ' ')"
	umount /mnt/rootview
}
step() {
	n=$1
	shift
	if [ "$n" -le "$k" ]; then echo "line $n: $*"; "$@"; echo "  exit $?"; fi
}
state before
step 1 systemctl stop aether-server
step 2 umount /var/lib/aether
step 3 grep -q '[[:space:]]/var/lib/aether[[:space:]]' /etc/fstab
step 4 sed -i.before-cloudfield 's#[[:space:]]/var/lib/aether[[:space:]]# /var/lib/cloudfield #' /etc/fstab
step 5 mkdir /var/lib/cloudfield
step 6 mount /var/lib/cloudfield
step 7 rmdir /var/lib/aether
step 8 ln -s cloudfield /var/lib/aether
state "after line $k"
if [ "$early" = yes ]; then
	systemctl start aether-server
	sleep 6
	state "server started after line $k"
	journalctl -u aether-server --since "-20s" --no-pager | tail -n 6 | cut -c1-300
	journalctl --since "-20s" --no-pager | grep -i 'mount\|var-lib' | tail -n 10 | cut -c1-300
fi
if [ "$undo" = yes ]; then
	echo "undo:"
	if [ -L /var/lib/aether ]; then rm /var/lib/aether; fi
	if findmnt -n /var/lib/cloudfield >/dev/null; then umount /var/lib/cloudfield; fi
	if [ -d /var/lib/cloudfield ]; then rmdir /var/lib/cloudfield; echo "  rmdir cloudfield exit $?"; fi
	if [ -f /etc/fstab.before-cloudfield ]; then mv /etc/fstab.before-cloudfield /etc/fstab; fi
	mkdir -p /var/lib/aether
	mount /var/lib/aether
	echo "  undo mount exit $?"
	systemctl start aether-server
	sleep 6
	state "after undo"
fi
