#!/bin/sh
set -u
umount /mnt/f1-parent/aether
umount /mnt/f1-parent
rmdir /mnt/f1-parent
for fs in ext4 xfs btrfs; do umount /mnt/f1-$fs; done
for fs in ext4 xfs btrfs; do losetup -d "$(losetup -j /root/trial/f1-$fs.img | cut -d: -f1)"; done
for fs in ext4 xfs btrfs; do rmdir /mnt/f1-$fs; done
for fs in ext4 xfs btrfs; do rm /root/trial/f1-$fs.img; done
