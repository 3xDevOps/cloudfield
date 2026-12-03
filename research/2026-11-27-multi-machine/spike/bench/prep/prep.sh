#!/bin/sh
# Runs ON a test machine, as root. Puts the data directory on the local NVMe
# disk (XFS), installs build tools and Go, and clones the public repository.
# Usage: sudo sh prep.sh
set -eu
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq xfsprogs >/dev/null
# The local disk is the NVMe disk with no partitions.
dev=""
for d in $(lsblk -dno NAME | grep '^nvme'); do
  [ "$(lsblk -no NAME "/dev/$d" | wc -l)" = 1 ] && dev=$d
done
[ -n "$dev" ] || { echo "no unpartitioned NVMe disk found"; exit 1; }
if ! findmnt -n /var/lib/aether >/dev/null; then
  blkid "/dev/$dev" >/dev/null 2>&1 || mkfs.xfs -q "/dev/$dev"
  mkdir -p /var/lib/aether
  mount "/dev/$dev" /var/lib/aether
fi
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq git make gcc curl jq stress-ng strace iperf3 >/dev/null
if [ ! -x /usr/local/go/bin/go ]; then
  curl -fsSL https://go.dev/dl/go1.26.11.linux-amd64.tar.gz -o /tmp/go.tgz
  tar -C /usr/local -xzf /tmp/go.tgz
fi
mkdir -p /var/lib/aether/build
chown cf /var/lib/aether/build
[ -d /var/lib/aether/build/cloudfield ] || sudo -u cf git clone -q https://github.com/3xDevOps/cloudfield /var/lib/aether/build/cloudfield
echo 'export PATH=$PATH:/usr/local/go/bin GOCACHE=/var/lib/aether/build/gocache GOMODCACHE=/var/lib/aether/build/gomod' > /etc/profile.d/go.sh
findmnt -no FSTYPE,TARGET /var/lib/aether
/usr/local/go/bin/go version
ls -l /dev/kvm
