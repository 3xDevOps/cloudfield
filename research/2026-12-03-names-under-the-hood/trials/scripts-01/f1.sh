#!/bin/sh
set -u
for fs in ext4 xfs btrfs; do
	truncate -s 1G /root/trial/f1-$fs.img
	if [ "$fs" = ext4 ]; then mkfs.ext4 -q -F /root/trial/f1-$fs.img; else mkfs.$fs -q /root/trial/f1-$fs.img; fi
	dev=$(losetup --find --show /root/trial/f1-$fs.img)
	mkdir -p /mnt/f1-$fs
	mount "$dev" /mnt/f1-$fs
	mkdir /mnt/f1-$fs/t
	echo "== $fs ($(findmnt -no FSTYPE /mnt/f1-$fs))"
	python3 -I /root/trial/exch.py /mnt/f1-$fs/t
done
echo "== a mount point exchanged with a link beside it"
mkdir -p /mnt/f1-parent
mount -t tmpfs trial /mnt/f1-parent
mkdir /mnt/f1-parent/aether
mount -t tmpfs trial2 /mnt/f1-parent/aether
ln -s cloudfield /mnt/f1-parent/cloudfield
python3 -I -c 'import ctypes,errno; l=ctypes.CDLL(None,use_errno=True); r=l.renameat2(-100,b"/mnt/f1-parent/aether",-100,b"/mnt/f1-parent/cloudfield",2); print("ok" if r==0 else errno.errorcode[ctypes.get_errno()])'
echo "== across two filesystems"
python3 -I -c 'import ctypes,errno; l=ctypes.CDLL(None,use_errno=True); r=l.renameat2(-100,b"/mnt/f1-xfs/t/cloudfield",-100,b"/mnt/f1-btrfs/t/cloudfield",2); print("ok" if r==0 else errno.errorcode[ctypes.get_errno()])'
mv /mnt/f1-parent/aether /mnt/f1-parent/cloudfield2
echo "mv exit $?"
rmdir /mnt/f1-parent/aether
echo "rmdir exit $?"
