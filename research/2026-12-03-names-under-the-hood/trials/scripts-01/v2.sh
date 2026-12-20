#!/bin/sh
# V2 part B: PR 3's rewrite by hand on a saved VM, then wake
set -eu
. /root/trial/env.sh
systemctl stop aether-server
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
n=/var/lib/cloudfield/vm/$KEY
jq '(.. | strings) |= gsub("/var/lib/aether/"; "/var/lib/cloudfield/")' "$n/vm.json" > "$TRIAL/vm.json.new"
cat "$TRIAL/vm.json.new" > "$n/vm.json"
jq '(.. | strings) |= gsub("/var/lib/aether/"; "/var/lib/cloudfield/") | if .reveal then .reveal |= with_entries(.key |= gsub("/var/lib/aether/"; "/var/lib/cloudfield/")) else . end' "$n/launch.json" > "$TRIAL/launch.json.new"
cat "$TRIAL/launch.json.new" > "$n/launch.json"
sqlite3 /var/lib/cloudfield/aether.db "UPDATE runs SET worktree = replace(worktree, '/var/lib/aether/', '/var/lib/cloudfield/'); UPDATE run_repos SET worktree = replace(worktree, '/var/lib/aether/', '/var/lib/cloudfield/'); UPDATE member_merges SET archive_path = replace(archive_path, '/var/lib/aether/', '/var/lib/cloudfield/');"
grep -rl --include=alternates /var/lib/aether/ /var/lib/cloudfield/repos > "$TRIAL/alternates.txt" || true
echo "alternates rewritten: $(wc -l < "$TRIAL/alternates.txt")"
while read -r f; do sed -i 's#/var/lib/aether/#/var/lib/cloudfield/#g' "$f"; done < "$TRIAL/alternates.txt"
cloudfield-server config set data-dir /var/lib/cloudfield
echo "left naming /var/lib/aether/:"
grep -c /var/lib/aether/ "$n/vm.json" "$n/launch.json" "$n/snapshot/config.json" || true
jq -r '.resumed | keys[]?' "$n/vm.json" 2>/dev/null | head -n 8
systemctl start aether-server
sleep 10
set +e
sh /root/trial/vcheck.sh
u=aether-vm-$KEY.service
systemctl show -p ActiveState,TemporaryFileSystem,BindPaths,BindReadOnlyPaths "$u" | tr ' ' '\n' | sed 's/^/  /' | head -n 40
nsenter -t "$(systemctl show -p MainPID --value "$u")" -m ls -la /var/lib/aether "/var/lib/cloudfield/vm/$KEY" 2>&1 | head -n 30
journalctl -u aether-server --since "-5min" --no-pager | grep -i -E 'restore|vm runtime|from its disk|error' | tail -n 20 | cut -c1-500
