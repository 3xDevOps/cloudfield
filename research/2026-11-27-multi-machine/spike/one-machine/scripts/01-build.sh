#!/bin/sh
# Runs ON the track A machine as root (sudo sh 01-build.sh). Needs the
# repository cloned at /var/lib/aether/build/cloudfield and Go at
# /usr/local/go/bin (prep.sh). Installs Docker from Ubuntu's archive, builds
# the server, the client, the mock ACP agent and the guest kernel from
# origin/main, and installs the server for session VMs.
# The dashboard is NOT built: web/dist gets one placeholder file so the
# embed compiles. Nothing in track A uses the dashboard.
set -eu
export DEBIAN_FRONTEND=noninteractive
export PATH=$PATH:/usr/local/go/bin
export GOCACHE=/var/lib/aether/build/gocache GOMODCACHE=/var/lib/aether/build/gomod
export HOME=/root
src=/var/lib/aether/build/cloudfield
command -v docker >/dev/null || apt-get install -y -qq docker.io >/dev/null
systemctl enable --now docker
git config --global --add safe.directory "$src"
cd "$src"
git fetch -q origin main
git checkout -q --detach origin/main
git rev-parse HEAD
mkdir -p web/dist dist
[ -e web/dist/index.html ] || echo '<!doctype html><title>spike build: no dashboard</title>' > web/dist/index.html
CGO_ENABLED=0 go build -o dist/ ./cmd/aether-server ./cmd/aether
CGO_ENABLED=0 go build -o dist/acp-mock ./internal/acphost/acpmock/agent
ls -l dist
[ -s dist/aether-vmlinux-x86_64 ] || make kernel KERNEL_CACHE=/var/lib/aether/build/kernel-cache
sha256sum dist/aether-vmlinux-x86_64
mkdir -p /usr/local/lib/aether
install -m 0644 dist/aether-vmlinux-x86_64 /usr/local/lib/aether/vmlinux
install -m 0755 dist/aether-server /usr/local/bin/aether-server
install -m 0755 dist/aether /usr/local/bin/aether
ln -sf aether-server /usr/local/bin/cloudfield-server
ln -sf aether /usr/local/bin/cloudfield
echo BUILD-DONE
