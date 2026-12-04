#!/bin/sh
set -u
systemctl --version | head -n 1
uname -r
. /etc/os-release
echo "$PRETTY_NAME"
ls -l /dev/kvm 2>&1
grep -c -E 'vmx|svm' /proc/cpuinfo
lsblk -o NAME,SIZE,TYPE,MOUNTPOINT
free -m | head -n 2
nproc
