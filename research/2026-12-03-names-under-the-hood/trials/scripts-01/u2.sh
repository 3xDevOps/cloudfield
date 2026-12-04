#!/bin/sh
# usage: u2.sh <a|b>; the documented manual rollback (docs/install.md at v0.10.0), line by line, on layout H after U1
set -u
show() {
	ls -l /usr/local/bin/ | grep -E 'aether|cloudfield' | awk '{print "  " $1, $9, $10, $11}'
}
if [ "$1" = b ]; then
	mv /usr/local/bin/cloudfield-server.prev /usr/local/bin/aether-server.prev; echo "prep mv server.prev exit $?"
	mv /usr/local/bin/cloudfield.prev /usr/local/bin/aether.prev; echo "prep mv cli.prev exit $?"
fi
show
systemctl stop aether-server; echo "line 1 stop exit $?"
mv /usr/local/bin/aether-server.prev /usr/local/bin/aether-server; echo "line 2 mv server exit $?"
show
mv /usr/local/bin/aether.prev /usr/local/bin/aether; echo "line 3 mv cli exit $?"
show
if [ -e /var/lib/aether/server-update/aether.db.pre-update ]; then echo "pre-update snapshot present"; else echo "no aether.db.pre-update: database lines skipped, as the doc says"; fi
systemctl start aether-server; echo "line 6 start exit $?"
sleep 6
systemctl show -p Id,ActiveState,NRestarts,ExecMainStatus aether-server
exe=$(readlink /proc/$(systemctl show -p MainPID --value aether-server)/exe)
echo "running: $exe $(sha256sum "$exe" 2>/dev/null | cut -c1-16)"
echo "v0.9.0 file was: $(cat /root/trial/u1-before.sha)"
/usr/local/bin/aether-server version 2>&1 | head -n 1
/usr/local/bin/cloudfield-server version 2>&1 | head -n 1
