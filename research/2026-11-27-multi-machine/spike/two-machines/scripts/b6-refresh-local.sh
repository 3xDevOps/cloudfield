#!/bin/sh
# Runs ON <host>, after setup-machine.sh built the branch there. B6
# Refresh's control, "Local, as today": the same stand-in writers as
# b6-refresh.sh, the home served on the VMs' own machine by the engine's
# home share (as main serves a member home), no link, no process on
# <primary>. One engine per machine (two collide on tap devices), so the
# host agent and its freeze timer are stopped first and left stopped.
# Usage: b6-refresh-local.sh [modes] [N]
set -eu
bin=/var/lib/aether/spike-bin
sudo systemctl stop spike-host spike-freeze.timer spike-freeze.service 2>/dev/null || true
if systemctl list-units --no-legend 'aether-vm-*' | grep -q .; then
  echo "VM units are running; not starting a second engine" >&2
  exit 1
fi
sudo "$bin/spike-primary" refresh-local --dir /var/lib/aether/spike-local --kernel "$bin/vmlinux" \
  --server "$bin/aether-server" --writer "$bin/spike-writer" --modes "${1:-claude,codex,opencode}" --n "${2:-300}" \
  2>/tmp/refresh-local.log || { tail -20 /tmp/refresh-local.log >&2; exit 1; }
