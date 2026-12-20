#!/bin/sh
# Runs ON <primary>. Starts the link's fault point as the unit spike-proxy:
# the host dials port 7422, the proxy dials spike-primary on 127.0.0.1:7423,
# and takes commands on 127.0.0.1:7424 (see fault.sh).
# Usage: start-proxy.sh
set -eu
sudo systemctl stop spike-proxy 2>/dev/null || true
sudo systemd-run --quiet --collect --unit=spike-proxy /var/lib/aether/spike-bin/spike-primary proxy --listen :7422 --to 127.0.0.1:7423 --ctl 127.0.0.1:7424
sleep 1
/var/lib/aether/spike-bin/spike-primary proxyctl status
