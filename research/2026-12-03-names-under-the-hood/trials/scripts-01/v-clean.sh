#!/bin/sh
# after a V case: close the session, put the data directory back
set -u
. /root/trial/env.sh
su - trial -c "cloudfield close $VSID --outcome abandoned < /dev/null"
systemctl stop aether-server
for u in $(systemctl list-units --no-pager --no-legend --plain 'aether-vm-*' | awk '{print $1}'); do systemctl stop "$u"; done
cloudfield-server config set data-dir /var/lib/aether > /dev/null
if [ -L /var/lib/aether ]; then rm /var/lib/aether; mv /var/lib/cloudfield /var/lib/aether; fi
sqlite3 /var/lib/aether/aether.db "UPDATE runs SET worktree = replace(worktree, '/var/lib/cloudfield/', '/var/lib/aether/'); UPDATE run_repos SET worktree = replace(worktree, '/var/lib/cloudfield/', '/var/lib/aether/'); UPDATE member_merges SET archive_path = replace(archive_path, '/var/lib/cloudfield/', '/var/lib/aether/');"
rm -f /root/trial/env-v.sh
systemctl start aether-server
sleep 5
echo "v-clean: $(systemctl is-active aether-server) $(stat -c '%F' /var/lib/aether)"
