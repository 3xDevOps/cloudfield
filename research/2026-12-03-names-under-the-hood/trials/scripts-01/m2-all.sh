#!/bin/sh
# runs every M2 variant, resetting to the start state after each; logs in /root/trial/m2-logs
set -u
mkdir -p /root/trial/m2-logs
cd /root/trial/m2-logs
for e in no yes; do
	for k in 1 2 3 4 5 6 7 8; do
		sh /root/trial/m2.sh $k $e yes > m2-$k-$e.log 2>&1
		sh /root/trial/m-reset.sh m2-$k-$e > reset-$k-$e.log 2>&1
	done
done
sh /root/trial/m2.sh 8 no no > m2-finish.log 2>&1
systemctl daemon-reload
systemctl start aether-server
sleep 6
{
	echo "-- finish + daemon-reload + start"
	findmnt -n /var/lib/aether; findmnt -n /var/lib/cloudfield
	stat -c '%N %F' /var/lib/aether /var/lib/cloudfield
	echo "server $(systemctl is-active aether-server)"
	systemctl list-units --all --no-pager --no-legend 'var-lib-*.mount'
	ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key | cut -c1-24
	sqlite3 -readonly /var/lib/aether/aether.db 'select count(*) from runs'
	journalctl -u aether-server --since "-20s" --no-pager | tail -n 5 | cut -c1-300
} >> m2-finish.log 2>&1
sh /root/trial/m-reset.sh m2-finish > reset-finish.log 2>&1
echo ALL-DONE > done
