#!/bin/sh
# V4: a cold start after the move (data-dir new): the new unit's binds
set -u
. /root/trial/env.sh
cp /root/trial/quiet2.sh /home/trial/quiet2.sh
id=$(su - trial -c "cd ~/quiet && cloudfield session cold --workspace quiet --agent fake < /dev/null" | awk '/^session /{print $2}')
echo "cold session ${id:+started}"
sleep 10
u=aether-vm-$id.service
echo "unit $(systemctl is-active "$u")"
systemctl show -p TemporaryFileSystem,BindPaths,BindReadOnlyPaths "$u" | tr ' ' '\n' | grep -c /var/lib/aether/
systemctl show -p TemporaryFileSystem,BindPaths "$u" | tr ' ' '\n' | grep -E 'TemporaryFileSystem|BindPaths' | cut -c1-120
grep -c /var/lib/aether/ "/var/lib/cloudfield/vm/$id/launch.json" "/var/lib/cloudfield/vm/$id/vm.json"
su - trial -c "cloudfield help" 2>&1 | grep -i -E 'relaunch|restart|reopen' | head -n 5
su - trial -c "cloudfield close $id --outcome abandoned < /dev/null"
