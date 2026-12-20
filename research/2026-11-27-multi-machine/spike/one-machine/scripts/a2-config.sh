#!/bin/sh
# A2. Runs ON the track A machine as root (h.sh -f a2-config.sh <raise|restore>).
# raise:   keeps /etc/aether/server.conf as /etc/aether/server.conf.spike-a2,
#          sets run-memory to 12 GiB so three session VMs can together hold
#          more than this 32 GiB host has (at the default 8 GiB they top out
#          near 25 GiB and the brake's floor is never reached), restarts the
#          server.
# restore: puts the kept file back and restarts the server.
set -eu
case $1 in
raise)
  [ -e /etc/aether/server.conf.spike-a2 ] || cp -p /etc/aether/server.conf /etc/aether/server.conf.spike-a2
  aether-server config set run-memory 12884901888 ;;
restore)
  cp -p /etc/aether/server.conf.spike-a2 /etc/aether/server.conf
  rm /etc/aether/server.conf.spike-a2 ;;
esac
systemctl restart aether-server
sleep 3
systemctl is-active aether-server
grep -v '^#' /etc/aether/server.conf | grep .
