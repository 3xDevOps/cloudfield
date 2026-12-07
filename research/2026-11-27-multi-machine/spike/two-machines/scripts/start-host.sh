#!/bin/sh
# Runs ON <host>. Starts the host agent as the unit spike-host, dialing the
# primary's fault proxy. By default systemd restarts it one second after it
# dies; with "norestart" it stays dead (B8: the timer must freeze without it).
# The agent installs the freeze timer spike-freeze.timer and pushes it back
# at each heartbeat answer.
# Usage: start-host.sh <primary's private address> [norestart] [extra spike-host flags]
set -eu
bin=/var/lib/aether/spike-bin
addr=$1
shift
restart="--property=Restart=always --property=RestartSec=1 --property=StartLimitIntervalSec=0"
if [ "${1:-}" = norestart ]; then
  restart=""
  shift
fi
sudo systemctl stop spike-host 2>/dev/null || true
sudo systemctl reset-failed spike-host 2>/dev/null || true
sudo systemd-run --quiet --collect --unit=spike-host $restart \
  "$bin/spike-host" --dir /var/lib/aether/spike-host --kernel "$bin/vmlinux" --server "$bin/aether-server" --primary "$addr:7422" "$@"
sleep 2
systemctl is-active spike-host
