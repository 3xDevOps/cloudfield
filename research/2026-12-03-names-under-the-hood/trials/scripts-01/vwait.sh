#!/bin/sh
# wait (at most 8 minutes) until the session VM is saved again
set -u
. /root/trial/env.sh
d=/var/lib/aether/vm/$KEY
sleep 20
i=0
until [ -f "$d/snapshot/config.json" ] && ! systemctl is-active -q "aether-vm-$KEY.service"; do i=$((i+1)); if [ $i -gt 90 ]; then echo "no save after 8 minutes"; exit 1; fi; sleep 5; done
echo "saved after about $((20+i*5))s"
