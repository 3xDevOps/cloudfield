#!/bin/sh
# usage: setup-server.sh <version> [install flags...]
set -eu
ver=$1
shift
mkdir -p /root/trial
systemctl --version | head -n 1
uname -r
. /etc/os-release
echo "$PRETTY_NAME"
export DEBIAN_FRONTEND=noninteractive
apt-get update -q
apt-get install -y -q git openssh-client jq sqlite3 curl python3 xfsprogs btrfs-progs qemu-utils > /dev/null
if ! command -v docker > /dev/null; then curl -fsSL https://get.docker.com | sh > /root/trial/docker-install.log 2>&1; fi
docker version --format '{{.Server.Version}}'
curl -fsSL "https://raw.githubusercontent.com/3xDevOps/cloudfield/$ver/scripts/install.sh" | sh -s -- --version "$ver" --role none
cloudfield-server install "$@"
printf '%s\n' 'CLOUDFIELD_FAKE_AGENT="sh /workspace/agent.sh"' 'AETHER_NO_UPDATE_CHECK=1' > /etc/aether/aether-server.env
chmod 600 /etc/aether/aether-server.env
systemctl daemon-reload
systemctl enable --now aether-server
sleep 5
systemctl is-active aether-server
ls -l /usr/local/bin/aether-server /usr/local/bin/cloudfield-server /usr/local/bin/aether /usr/local/bin/cloudfield
ls -l /etc/systemd/system/aether-server.service /etc/systemd/system/cloudfield-server.service /etc/systemd/system/aether.slice
ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key | cut -c1-20
id trial > /dev/null 2>&1 || useradd --create-home --shell /bin/bash trial
echo setup-server-done
