#!/bin/sh
# Runs ON a machine with the VM prerequisites (setup-machine.sh). B1's local
# half: launches and the terminal figures with the engine in the measuring
# process, no link. Prints the result file.
# Usage: bench-local.sh [launches]
set -eu
bin=/var/lib/aether/spike-bin
out=/var/lib/aether/spike-out
sudo mkdir -p "$out"
sudo "$bin/spike-primary" bench-local --dir /var/lib/aether/spike-local --kernel "$bin/vmlinux" --server "$bin/aether-server" \
  --launches "${1:-6}" --out "$out/bench-local.json" 2>"/tmp/bench-local.log" || { tail -20 /tmp/bench-local.log >&2; exit 1; }
cat "$out/bench-local.json"
