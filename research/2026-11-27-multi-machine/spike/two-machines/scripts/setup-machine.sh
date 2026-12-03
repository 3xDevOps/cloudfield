#!/bin/sh
# Runs ON <primary> and ON <host>, as a user with sudo. Needs Go (prep.sh),
# the public repository cloned at /var/lib/aether/build/cloudfield, /dev/kvm
# and network access to GitHub and the package mirror.
# Fetches the pushed branch spike/multi-machine-prototype, builds
# aether-server, spike-host, spike-primary, spike-fsbench, spike-writer and acp-mock (the
# repository's ACP mock agent) into /var/lib/aether/spike-bin,
# downloads the guest kernel of a public release (checked against the
# release's checksums.txt) and installs what session VMs need with
# `aether-server vm install`.
# Usage: sh setup-machine.sh
set -eu
. /etc/profile.d/go.sh
release=v0.11.0-nightly.5
repo=/var/lib/aether/build/cloudfield
bin=/var/lib/aether/spike-bin
url=https://github.com/3xDevOps/cloudfield/releases/download/$release

cd "$repo"
git fetch -q origin spike/multi-machine-prototype
git checkout -q --detach FETCH_HEAD
git log --oneline -1
sudo mkdir -p "$bin"
sudo chown "$(id -un)" "$bin"
CGO_ENABLED=0 go build -o "$bin/" ./cmd/aether-server ./cmd/spike-host ./cmd/spike-primary ./cmd/spike-fsbench ./cmd/spike-writer
CGO_ENABLED=0 go build -o "$bin/acp-mock" ./internal/acphost/acpmock/agent
# B6: the home a VM gets when the host serves it (the local comparison).
if [ -d /var/lib/aether/spike-host ]; then
  ph=/var/lib/aether/spike-host/home-placeholder
  sudo mkdir -p "$ph/.local/bin"
  sudo cp "$bin/spike-fsbench" "$bin/spike-writer" "$ph/"
  sudo cp "$bin/acp-mock" "$ph/.local/bin/"
fi
if [ ! -f "$bin/vmlinux" ]; then
  curl -fsSL -o "$bin/aether-vmlinux-x86_64" "$url/aether-vmlinux-x86_64"
  curl -fsSL -o "$bin/checksums.txt" "$url/checksums.txt"
  (cd "$bin" && grep ' aether-vmlinux-x86_64$' checksums.txt | sha256sum -c -)
  mv "$bin/aether-vmlinux-x86_64" "$bin/vmlinux"
fi
if ! command -v cloud-hypervisor >/dev/null; then
  sudo "$bin/aether-server" vm install --vm-kernel "$bin/vmlinux"
fi
cloud-hypervisor --version
ls -l "$bin"
