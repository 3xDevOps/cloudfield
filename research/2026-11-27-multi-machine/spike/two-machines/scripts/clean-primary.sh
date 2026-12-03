#!/bin/sh
# Runs ON <primary>. Removes what the second runner's runs left: the homes
# and their file service logs (no file service unit may be running), and
# the scratch pack directory. Keeps the journal and the keys.
set -u
if systemctl list-units --no-legend 'spike-home-*' | grep -q .; then
  echo "a file service unit is running; not cleaning" >&2
  systemctl list-units --no-legend 'spike-home-*'
  exit 1
fi
sudo sh -c 'rm -rf /var/lib/aether/spike-primary/homes/* /var/lib/aether/spike-primary/packs; rm -f /var/lib/aether/spike-primary/tunnel/*.home.sock*'
sudo du -sk /var/lib/aether/spike-primary
