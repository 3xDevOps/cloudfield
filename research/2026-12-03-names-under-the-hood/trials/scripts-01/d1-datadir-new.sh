#!/bin/sh
# D1 continued: data-dir set to the real path, as PR 3 does; pre-move container keeps /var/lib/aether sources.
set -u
. /root/trial/env.sh
systemctl stop aether-server
cloudfield-server config set data-dir /var/lib/cloudfield
echo "config set exit $?"
systemctl start aether-server
sleep 10
systemctl is-active aether-server
ctr=$(docker ps -q --filter label=aether.managed=true | head -n 1)
su - trial -c "cloudfield sessions" | head -n 6
echo "pre-move session tick $(docker exec "$ctr" tail -n 1 /workspace/tick.log) now $(date +%s)"
su - trial -c "cloudfield session tick3 --workspace demo --agent fake"
sleep 20
for c in $(docker ps -q --filter label=aether.managed=true); do
  if [ "$c" != "$ctr" ]; then echo "new container:"; docker inspect -f '{{range .Mounts}}{{.Source}} {{.Destination}}{{println}}{{end}}' "$c" | grep -v volumes; echo "tick $(docker exec "$c" tail -n 1 /workspace/tick.log) now $(date +%s)"; fi
done
echo "== docker stop/start of the pre-move session container"
docker stop "$ctr" > /dev/null
docker start "$ctr"
echo "start exit $?"
sleep 3
echo "pre-move session tick $(docker exec "$ctr" tail -n 1 /workspace/tick.log 2>&1) now $(date +%s)"
docker inspect -f '{{.State.Status}}' "$ctr"
