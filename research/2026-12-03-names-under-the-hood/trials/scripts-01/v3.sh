#!/bin/sh
# V3: a VM running at the move (PR 3's rewrite by hand), saved after it and woken
set -u
. /root/trial/env.sh
u=aether-vm-$KEY.service
echo "unit before the move: $(systemctl is-active "$u")"
systemctl stop aether-server
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
n=/var/lib/cloudfield/vm/$KEY
jq '(.. | strings) |= gsub("/var/lib/aether/"; "/var/lib/cloudfield/")' "$n/vm.json" > "$TRIAL/vm.json.new"
cat "$TRIAL/vm.json.new" > "$n/vm.json"
jq '(.. | strings) |= gsub("/var/lib/aether/"; "/var/lib/cloudfield/") | if .reveal then .reveal |= with_entries(.key |= gsub("/var/lib/aether/"; "/var/lib/cloudfield/")) else . end' "$n/launch.json" > "$TRIAL/launch.json.new"
cat "$TRIAL/launch.json.new" > "$n/launch.json"
sqlite3 /var/lib/cloudfield/aether.db "UPDATE runs SET worktree = replace(worktree, '/var/lib/aether/', '/var/lib/cloudfield/'); UPDATE run_repos SET worktree = replace(worktree, '/var/lib/aether/', '/var/lib/cloudfield/'); UPDATE member_merges SET archive_path = replace(archive_path, '/var/lib/aether/', '/var/lib/cloudfield/');"
cloudfield-server config set data-dir /var/lib/cloudfield > /dev/null
systemctl start aether-server
sleep 8
echo "unit after the move: $(systemctl is-active "$u")"
su - trial -c "cloudfield ssh $VSID 'kill -0 \$(cat /tmp/agent.pid) && echo agent-alive' < /dev/null"
i=0
until [ -f "$n/snapshot/config.json" ] && ! systemctl is-active -q "$u"; do i=$((i+1)); if [ $i -gt 60 ]; then echo "no save after 5 minutes"; break; fi; sleep 5; done
echo "saved after the move: about $((i*5))s"
grep -c /var/lib/aether/ "$n/snapshot/config.json" "$n/launch.json" "$n/vm.json"
ls -l "$n"/vsock.sock_* | sed 's/.* -> /vsock target -> /'
sh /root/trial/vcheck.sh
systemctl show -p BindPaths "$u" | tr ' ' '\n' | grep -c /var/lib/aether/
