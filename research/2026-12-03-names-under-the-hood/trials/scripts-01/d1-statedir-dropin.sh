#!/bin/sh
# D1 continued: the old unit text cannot start on the moved host (StateDirectory=aether is a link),
# so a drop-in stands in for PR 2's StateDirectory=cloudfield; data-dir stays /var/lib/aether.
set -u
. /root/trial/env.sh
mkdir -p /etc/systemd/system/aether-server.service.d
printf '%s\n' '[Service]' 'StateDirectory=' 'StateDirectory=cloudfield' > /etc/systemd/system/aether-server.service.d/statedir.conf
systemctl daemon-reload
systemctl reset-failed aether-server
systemctl restart aether-server
sleep 10
systemctl is-active aether-server
stat -c '%N %F mode=%a' /var/lib/aether /var/lib/cloudfield
ctr=$(docker ps -q --filter label=aether.managed=true | head -n 1)
su - trial -c "cloudfield sessions $SID" | head -n 6
echo "session tick now $(date +%s): $(docker exec "$ctr" tail -n 1 /workspace/tick.log)"
docker inspect -f '{{.State.Status}} started {{.State.StartedAt}}' "$ctr"
echo "== new session"
su - trial -c "cloudfield session tick2 --workspace demo --agent fake"
sleep 20
for c in $(docker ps -q --filter label=aether.managed=true); do
  if [ "$c" != "$ctr" ]; then echo "new container:"; docker inspect -f '{{range .Mounts}}{{.Source}} {{.Destination}}{{println}}{{end}}' "$c"; echo "tick $(docker exec "$c" tail -n 1 /workspace/tick.log) now $(date +%s)"; fi
done
echo "== server restart with both containers"
systemctl restart aether-server
sleep 15
su - trial -c "cloudfield sessions" | head -n 8
for c in $(docker ps -q --filter label=aether.managed=true); do echo "$c tick $(docker exec "$c" tail -n 1 /workspace/tick.log) now $(date +%s)"; done
journalctl -u aether-server --since "-2min" --no-pager -p warning | tail -n 15
