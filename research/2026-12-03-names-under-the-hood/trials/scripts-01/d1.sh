#!/bin/sh
set -u
. /root/trial/env.sh
systemctl --version | head -n 1
docker pull -q busybox:1.36
mkdir -p /var/lib/aether/trial-bind
docker run -d --name trial-runc -v /var/lib/aether/trial-bind:/w busybox:1.36 sh -c 'while :; do date +%s >> /w/runc; sleep 1; done'
docker run -d --runtime=sysbox-runc --name trial-sysbox -v /var/lib/aether/trial-bind:/w busybox:1.36 sh -c 'while :; do date +%s >> /w/sysbox; sleep 1; done'
ctr=$(docker ps -q --filter label=aether.managed=true | head -n 1)
echo "session container runtime: $(docker inspect -f '{{.HostConfig.Runtime}}' "$ctr")"
docker inspect -f '{{range .Mounts}}{{.Source}} {{.Destination}}{{println}}{{end}}' "$ctr" > /root/trial/d1-mounts-before.txt
cat /root/trial/d1-mounts-before.txt
echo "== before move: now $(date +%s), session tick $(docker exec "$ctr" tail -n 1 /workspace/tick.log)"
systemctl stop aether-server
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
systemctl start aether-server
sleep 10
echo "== after move: now $(date +%s)"
echo "runc $(tail -n 1 /var/lib/cloudfield/trial-bind/runc)"
echo "sysbox $(tail -n 1 /var/lib/cloudfield/trial-bind/sysbox)"
docker inspect -f '{{range .Mounts}}{{.Source}} {{.Destination}}{{println}}{{end}}' "$ctr" > /root/trial/d1-mounts-after.txt
diff /root/trial/d1-mounts-before.txt /root/trial/d1-mounts-after.txt && echo "mount sources unchanged"
docker restart trial-runc
echo "restart runc exit $?"
docker restart trial-sysbox
echo "restart sysbox exit $?"
sleep 5
echo "== after restart: now $(date +%s)"
echo "runc $(tail -n 1 /var/lib/cloudfield/trial-bind/runc)"
echo "sysbox $(tail -n 1 /var/lib/cloudfield/trial-bind/sysbox)"
docker exec trial-runc grep ' /w ' /proc/self/mountinfo
docker exec trial-sysbox grep ' /w ' /proc/self/mountinfo
su - trial -c "cloudfield sessions $SID" | head -n 8
echo "session tick now $(date +%s): $(docker exec "$ctr" tail -n 1 /workspace/tick.log)"
echo "== docker restart of the session container (stands in for a session restart)"
docker restart "$ctr"
echo "restart session ctr exit $?"
sleep 8
echo "session ctr state: $(docker inspect -f '{{.State.Status}}' "$ctr")"
echo "session tick now $(date +%s): $(docker exec "$ctr" tail -n 1 /workspace/tick.log 2>&1)"
echo "== server restart"
systemctl restart aether-server
sleep 10
su - trial -c "cloudfield sessions $SID" | head -n 8
echo "session tick now $(date +%s): $(docker exec "$ctr" tail -n 1 /workspace/tick.log 2>&1)"
echo "== new session after the move"
su - trial -c "cd ~/demo && cloudfield session tick2 --workspace demo --agent fake < /dev/null"
sleep 15
for c in $(docker ps -q --filter label=aether.managed=true); do echo "ctr $c"; docker inspect -f '{{range .Mounts}}{{.Source}} {{.Destination}}{{println}}{{end}}' "$c"; done
