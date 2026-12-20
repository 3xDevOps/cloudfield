#!/bin/sh
# F2 as designed, corrected for 249/v0.10.0: after the hand move the unit gets StateDirectory=cloudfield
# (S1) and data-dir /var/lib/cloudfield (D1: v0.10.0 refuses new sessions through the link), as PR 2/3 would.
set -u
. /root/trial/env.sh
list="aether.db repos transcripts homes logins signing-keys linear profiles mirrors workspace-secrets"
systemctl stop aether-server
cd /
tar czf "$TRIAL/pre-whole.tgz" var/lib/aether
args=""
for p in $list; do if [ -e "var/lib/aether/$p" ]; then args="$args var/lib/aether/$p"; fi; done
for p in var/lib/aether/checkouts/*.diffsnap; do if [ -e "$p" ]; then args="$args $p"; fi; done
echo "list args: $args"
tar czf "$TRIAL/pre-list.tgz" $args
ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key | cut -c1-20 > "$TRIAL/key-archive.txt"
sqlite3 -readonly /var/lib/aether/aether.db 'select count(*) from runs' > "$TRIAL/rows-archive.txt"
echo "archive key $(cat "$TRIAL/key-archive.txt") rows $(cat "$TRIAL/rows-archive.txt")"
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
mv /var/lib/cloudfield/aether.db /var/lib/cloudfield/cloudfield.db
ln -s cloudfield.db /var/lib/cloudfield/aether.db
mkdir -p /etc/systemd/system/aether-server.service.d
printf '%s\n' '[Service]' 'StateDirectory=' 'StateDirectory=cloudfield' > /etc/systemd/system/aether-server.service.d/statedir.conf
systemctl daemon-reload
cloudfield-server config set data-dir /var/lib/cloudfield > /dev/null
systemctl start aether-server
sleep 5
echo "moved: server $(systemctl is-active aether-server)"
su - trial -c "cloudfield session after-move --workspace demo --agent fake"
sleep 5
systemctl stop aether-server
echo "live rows $(sqlite3 -readonly /var/lib/cloudfield/cloudfield.db 'select count(*) from runs')"
tar czf "$TRIAL/post-whole-new.tgz" var/lib/cloudfield
tar czf "$TRIAL/post-whole-old.tgz" var/lib/aether
tar czf "$TRIAL/post-list-old.tgz" $args
echo "post-list-old exit $?"
for a in pre-whole pre-list post-whole-new post-whole-old post-list-old; do echo "== $a: $(tar tzf "$TRIAL/$a.tgz" | wc -l) members"; tar tvzf "$TRIAL/$a.tgz" | grep -E 'aether\.db$|cloudfield\.db$|aether\.db ->|var/lib/aether/?$|var/lib/aether ->' | awk '{print $1, $6, $7, $8}'; done
rm -rf "$TRIAL/live-copy"
cp -a /var/lib/cloudfield "$TRIAL/live-copy"
echo "f2 done"
