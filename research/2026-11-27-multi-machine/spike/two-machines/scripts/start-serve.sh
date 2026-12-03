#!/bin/sh
# Runs ON <primary>, with spike-proxy running there. Starts the primary
# daemon as the unit spike-serve: it accepts the host's link behind the
# proxy, journals every call, sends an unknown call again after a
# reconnect, reattaches on each link-up (list, stop ended generations, hold
# unknown VMs, thaw the group) and takes commands from ctl.sh.
# Usage: start-serve.sh
set -eu
bin=/var/lib/aether/spike-bin
sudo systemctl stop spike-serve 2>/dev/null || true
sudo systemctl reset-failed spike-serve 2>/dev/null || true
sudo mkdir -p /var/lib/aether/spike-out
sudo systemd-run --quiet --collect --unit=spike-serve "$bin/spike-primary" serve --dir /var/lib/aether/spike-primary
sleep 3
systemctl is-active spike-serve
