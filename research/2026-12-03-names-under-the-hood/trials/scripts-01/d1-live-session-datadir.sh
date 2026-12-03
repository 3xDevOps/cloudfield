#!/bin/sh
# D1 part 2: a live pre-move session across the move, data-dir old then new
set -u
. /root/trial/env.sh
tick() {
	c=$(docker ps -q --filter label=aether.managed=true --filter "name=$1" | head -n 1)
	echo "  $1 ctr=${c:+present} status=$(su - trial -c "cloudfield sessions $1" | awk '$1=="state"{print $2}') now=$(date +%s) tick=$(docker exec "$c" tail -n 1 /workspace/tick.log 2>&1)"
}
echo "== undo the first move"
systemctl stop aether-server
rm /var/lib/aether
mv /var/lib/cloudfield /var/lib/aether
systemctl start aether-server
sleep 8
s=$(su - trial -c "cd ~/demo && cloudfield session pre-move --workspace demo --agent fake < /dev/null" | awk '{print $2}')
echo "pre-move session started"
sleep 20
docker ps --filter label=aether.managed=true --format '{{.Names}}'
tick "$s"
echo "== move, data-dir still /var/lib/aether (read through the link)"
systemctl stop aether-server
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
systemctl start aether-server
sleep 15
systemctl is-active aether-server
tick "$s"
journalctl -u aether-server --since "-30s" --no-pager -p warning | tail -n 10
echo "== data-dir set to /var/lib/cloudfield, server restarted"
systemctl stop aether-server
cloudfield-server config set data-dir /var/lib/cloudfield
echo "config set exit $?"
systemctl start aether-server
sleep 15
systemctl is-active aether-server
tick "$s"
journalctl -u aether-server --since "-30s" --no-pager -p warning | tail -n 10
echo "== new session with data-dir new"
n=$(su - trial -c "cd ~/demo && cloudfield session post-move --workspace demo --agent fake < /dev/null" | awk '{print $2}')
echo "new session: ${n:+started}"
sleep 20
tick "$n"
for c in $(docker ps -q --filter label=aether.managed=true); do echo "ctr $(docker inspect -f '{{.Name}}' "$c" | sed 's/run-[a-z0-9]*/<id>/')"; docker inspect -f '{{range .Mounts}}{{.Source}} {{.Destination}}{{println}}{{end}}' "$c" | grep -v docker/volumes; done
echo "== pre-move session container restarted by docker"
c=$(docker ps -q --filter label=aether.managed=true --filter "name=$s" | head -n 1)
docker inspect -f '{{.HostConfig.RestartPolicy.Name}}' "$c"
echo "SA=$s" > /root/trial/d1b-ids
echo "SB=$n" >> /root/trial/d1b-ids
