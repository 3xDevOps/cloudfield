#!/bin/sh
# usage: f2-restore.sh <archive> <plain|keep|steps>; as designed, plus the key and rows at both paths
# and at the server's data-dir (/var/lib/cloudfield on the moved host).
set -u
. /root/trial/env.sh
a=$1
how=$2
echo "######## restore $a $how"
systemctl stop aether-server
rm -rf /var/lib/cloudfield.before-restore
rm -rf /var/lib/cloudfield
if [ -d /var/lib/aether ] && [ ! -L /var/lib/aether ]; then rm -rf /var/lib/aether; fi
if [ ! -L /var/lib/aether ]; then ln -s cloudfield /var/lib/aether; fi
cp -a "$TRIAL/live-copy" /var/lib/cloudfield
cd /
case $how in
plain) tar xzf "$TRIAL/$a.tgz" -C / ; echo "tar exit $?" ;;
keep) tar xzf "$TRIAL/$a.tgz" -C / --keep-directory-symlink ; echo "tar exit $?" ;;
steps)
	mv /var/lib/cloudfield /var/lib/cloudfield.before-restore
	tar xzf "$TRIAL/$a.tgz" -C /
	echo "tar exit $?"
	for d in ssh edge push slack; do if [ -d /var/lib/cloudfield.before-restore/$d ] && [ ! -e /var/lib/aether/$d ]; then cp -a /var/lib/cloudfield.before-restore/$d /var/lib/aether/; echo "copied back $d exit $?"; fi; done
	;;
esac
stat -c '%N %F' /var/lib/aether /var/lib/cloudfield /var/lib/cloudfield/aether.db /var/lib/cloudfield/cloudfield.db /var/lib/aether/aether.db 2>&1
systemctl reset-failed aether-server
systemctl start aether-server
sleep 5
echo "server $(systemctl is-active aether-server) restarts=$(systemctl show -p NRestarts --value aether-server) status=$(systemctl show -p ExecMainStatus --value aether-server)"
journalctl -u aether-server --since "-15s" --no-pager -p warning | grep -v STATE_DIRECTORY | tail -n 5 | cut -c1-220
echo "archive key $(cat "$TRIAL/key-archive.txt") rows $(cat "$TRIAL/rows-archive.txt")"
echo "key at /var/lib/aether/ssh:     $(ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key 2>&1 | cut -c1-20)"
echo "key at /var/lib/cloudfield/ssh: $(ssh-keygen -lf /var/lib/cloudfield/ssh/host_ed25519_key 2>&1 | cut -c1-20)"
echo "rows /var/lib/aether/aether.db: $(sqlite3 -readonly /var/lib/aether/aether.db 'select count(*) from runs' 2>&1)"
echo "rows /var/lib/cloudfield/aether.db (data-dir): $(sqlite3 -readonly /var/lib/cloudfield/aether.db 'select count(*) from runs' 2>&1)"
su - trial -c "cloudfield sessions" > /dev/null 2>/tmp/f2-client.err
echo "client exit $? $(head -c 200 /tmp/f2-client.err)"
if [ "$how" = steps ] && [ -d /var/lib/cloudfield.before-restore ]; then echo "Q21 set-aside only: $(cd /var/lib/cloudfield.before-restore && ls -A | sort > /tmp/f2-a; ls -A /var/lib/aether/ 2>/dev/null | sort > /tmp/f2-b; comm -23 /tmp/f2-a /tmp/f2-b | tr '\n' ' ')"; fi
