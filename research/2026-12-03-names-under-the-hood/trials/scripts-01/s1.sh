#!/bin/sh
# S1 as designed, plus the stand-in oneshot unit trial-state.service in the same three states.
set -u
. /root/trial/env.sh
show() {
	stat -c '%N %F mode=%a' /var/lib/aether /var/lib/cloudfield 2>&1
	systemctl is-active aether-server
	systemctl show -p RequiresMountsFor,StateDirectory,NRestarts aether-server
	journalctl -u aether-server --since "-1min" --no-pager | grep -iv 'session\|scheduler' | tail -n 4
	ssh-keygen -lf /var/lib/cloudfield/ssh/host_ed25519_key 2>&1 | cut -c1-20
}
echo "== link to a live directory"
systemctl stop aether-server
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
systemctl start aether-server
sleep 5
show
echo "== target mode 0755"
systemctl stop aether-server
chmod 0755 /var/lib/cloudfield
systemctl start aether-server
sleep 5
show
echo "== dangling link"
systemctl stop aether-server
mv /var/lib/cloudfield /var/lib/cloudfield.aside
systemctl start aether-server
sleep 5
show
ls -la /var/lib/cloudfield /var/lib/aether/ 2>&1 | head -n 5
systemctl stop aether-server
echo "== stand-in trial-state.service"
printf '%s\n' '[Service]' 'Type=oneshot' 'RemainAfterExit=yes' 'StateDirectory=trialaether' 'StateDirectoryMode=0700' 'ExecStart=/bin/ls -la /var/lib/trialaether/' > /etc/systemd/system/trial-state.service
systemctl daemon-reload
mkdir -p /var/lib/trialcloudfield
echo data > /var/lib/trialcloudfield/f
ln -s trialcloudfield /var/lib/trialaether
for st in live mode0755 dangling; do
	echo "-- stand-in $st"
	if [ $st = mode0755 ]; then chmod 0755 /var/lib/trialcloudfield; fi
	if [ $st = dangling ]; then mv /var/lib/trialcloudfield /var/lib/trialcloudfield.aside; fi
	systemctl restart trial-state
	echo "start exit $?"
	journalctl -u trial-state -n 3 --no-pager -o cat
	stat -c '%N %F mode=%a' /var/lib/trialaether /var/lib/trialcloudfield 2>&1
	systemctl stop trial-state
done
