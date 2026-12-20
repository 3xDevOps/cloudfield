#!/bin/sh
# Runs ON <primary>, with spike-serve there and spike-host on <host>. B6's
# replay gate. For the file service as built ("plain") and with request ids
# and kept results ("kept"), a VM whose home is served by the primary:
#  - the service drops every connection after an operation ran and before
#    its answer (home-drop): an exclusive create, an append, a rename;
#  - kept only: the same for an append whose kept result is also lost;
#  - the real link cut (fault.sh cut, 3 s) three times during 3000 appends
#    of numbered lines, then a count of lines and of duplicates.
# Usage: b6-replay.sh [plain|kept ...]
set -u
ctl() { sudo /var/lib/aether/spike-bin/spike-primary ctl "$@"; }
for mode in ${*:-plain kept}; do
  vm=b6r-$mode-$(date +%s)
  echo "===== $mode ($vm)"
  if [ "$mode" = kept ]; then ctl home-start "$vm" -kept; else ctl home-start "$vm"; fi
  ctl launch -remote-home "$vm"
  ctl exec "$vm" 'grep aether-home /proc/mounts; ls -a /root | head'
  echo "--- exclusive create, answer dropped"
  ctl home-drop "$vm" Open
  ctl exec "$vm" 'set -C; echo one > /root/excl; echo "create exit=$?"; cat /root/excl'
  echo "--- append, answer dropped"
  ctl exec "$vm" 'echo first > /root/app'
  ctl home-drop "$vm" Write
  ctl exec "$vm" 'echo second >> /root/app; echo "append exit=$?"; cat /root/app'
  echo "--- rename, answer dropped"
  ctl exec "$vm" 'echo r > /root/ra'
  ctl home-drop "$vm" Rename
  ctl exec "$vm" 'mv /root/ra /root/rb; echo "rename exit=$?"; ls /root/ra /root/rb'
  if [ "$mode" = kept ]; then
    echo "--- append, answer dropped and the kept result lost"
    ctl home-drop "$vm" Write lose
    ctl exec "$vm" 'echo third >> /root/app; echo "append exit=$?"; cat /root/app'
  fi
  echo "--- 3000 appends, the link cut three times for 3 s"
  ctl exec "$vm" 'cat > /tmp/loop.sh <<"EOF"
start=$(date +%s)
for i in $(seq 1 3000); do echo $i >> /root/loop || echo "append $i failed"; done
echo "took $(( $(date +%s) - start )) s"
sort /root/loop > /tmp/sorted
seq 1 3000 | sort > /tmp/all
echo "lines $(wc -l < /root/loop) duplicates $(uniq -d /tmp/sorted | wc -l) missing $(comm -23 /tmp/all /tmp/sorted | wc -l)"
EOF
nohup sh /tmp/loop.sh > /tmp/loop.out 2>&1 && touch /tmp/loop.done &'
  sleep 2
  for i in 1 2 3; do /var/lib/aether/spike-bin/spike-primary proxyctl cut; sleep 3; /var/lib/aether/spike-bin/spike-primary proxyctl heal; sleep 4; done
  sleep 8
  ctl exec "$vm" 'for i in $(seq 1 120); do [ -e /tmp/loop.done ] && break; sleep 1; done; cat /tmp/loop.out'
  echo "--- the service's log of mutating calls that were not plain runs, and drops"
  sudo grep -E -v '"errno":0,"error":"".*"outcome":"ran"' "/var/lib/aether/spike-primary/tunnel/$vm.home.sock.log" | grep -v '"dropped_answer"' | head -n 20
  sudo grep '"dropped_answer"' "/var/lib/aether/spike-primary/tunnel/$vm.home.sock.log"
  ctl destroy "$vm"
  ctl home-stop "$vm"
done
