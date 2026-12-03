#!/bin/sh
# usage: m-prep.sh <fstab|none|unit>; sets how the data disk is mounted at /var/lib/aether
set -u
. /root/trial/env.sh
dev=$(readlink -f "$DEV")
uuid=$(blkid -s UUID -o value "$dev")
systemctl stop aether-server
systemctl disable --now var-lib-aether.mount > /dev/null 2>&1
systemctl disable --now var-lib-cloudfield.mount > /dev/null 2>&1
rm -f /etc/systemd/system/var-lib-aether.mount /etc/systemd/system/var-lib-cloudfield.mount
if [ -L /var/lib/aether ]; then rm /var/lib/aether; fi
while findmnt -n /var/lib/aether > /dev/null; do umount /var/lib/aether || break; done
if findmnt -n /var/lib/cloudfield > /dev/null; then umount /var/lib/cloudfield; fi
l=/root/trial/left-${2:-prep}
if [ -d /var/lib/cloudfield ] && [ -n "$(ls -A /var/lib/cloudfield)" ]; then mkdir -p "$l"; mv /var/lib/cloudfield "$l/cloudfield"; echo "moved files left in /var/lib/cloudfield to $l"; fi
if [ -d /var/lib/cloudfield ]; then rmdir /var/lib/cloudfield; fi
if [ -d /var/lib/aether ] && [ -n "$(ls -A /var/lib/aether)" ]; then mkdir -p "$l"; mv /var/lib/aether "$l/aether"; echo "moved files left on the root disk at /var/lib/aether to $l"; fi
cp /root/trial/fstab.orig /etc/fstab
rm -f /etc/fstab.before-cloudfield
mkdir -p /var/lib/aether
case $1 in
fstab) echo "UUID=$uuid /var/lib/aether xfs defaults 0 2" >> /etc/fstab; systemctl daemon-reload; mount /var/lib/aether ;;
none) systemctl daemon-reload; mount "$dev" /var/lib/aether ;;
unit)
	printf '%s\n' '[Mount]' "What=/dev/disk/by-uuid/$uuid" 'Where=/var/lib/aether' 'Type=xfs' '[Install]' 'WantedBy=local-fs.target' > /etc/systemd/system/var-lib-aether.mount
	systemctl daemon-reload
	systemctl enable --now var-lib-aether.mount
	;;
esac
systemctl start aether-server
sleep 4
echo "prep $1: $(findmnt -n -o SOURCE /var/lib/aether) server $(systemctl is-active aether-server) $(ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key | cut -c1-24)"
