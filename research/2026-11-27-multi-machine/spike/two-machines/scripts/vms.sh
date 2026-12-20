#!/bin/sh
# Runs ON a machine. Lists the VM units and VM directories left on it; none
# should be left between runs.
# Usage: vms.sh
systemctl list-units --no-legend --all "aether-vm-*" || true
sudo ls /var/lib/aether/spike-host/vm /var/lib/aether/spike-local/vm 2>/dev/null || true
ip -br link | grep -c tap || true
