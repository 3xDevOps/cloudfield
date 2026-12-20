#!/bin/sh
# Runs ON <host>, as a user with sudo, with spike-host started by
# start-host.sh ... norestart (so a killed agent stays dead). B8's steps on
# the host; every time is this machine's clock.
#   b8-host.sh kill               SIGKILL the agent, then watch the group's
#                                 cgroup.events every 10 ms until frozen 1 (60 s)
#   b8-host.sh thaw-vm <vm>       what the brake's per-VM thaw does (write 0 to
#                                 the VM unit's cgroup.freeze), then report
#   b8-host.sh state <vm>         the group's and the VM's freeze state, and
#                                 whether the guest's helper answers (3 s)
#   b8-host.sh noconfirm on|off   stand-in for a freeze that cannot be
#                                 confirmed: the timer's freeze writes nothing
#   b8-host.sh log                the freeze log of the agent and the timer
set -eu
dir=/var/lib/aether/spike-host
group=/sys/fs/cgroup/aether.slice
now() { date -u +%Y-%m-%dT%H:%M:%S.%NZ; }
state() {
  echo "group: $(tr '\n' ' ' <$group/cgroup.events) freeze=$(cat $group/cgroup.freeze)"
  vm=$group/aether-vm-$1.service
  echo "vm: $(tr '\n' ' ' <$vm/cgroup.events) freeze=$(cat $vm/cgroup.freeze)"
  sudo /var/lib/aether/spike-bin/spike-host probe --vm "$1" --timeout 3s
  echo "fence: $(sudo nft list table inet spike_fence >/dev/null 2>&1 && echo on || echo off)"
  echo "timer: $(systemctl show -p ActiveState,Result --value spike-freeze.timer | tr '\n' ' ')"
}
case $1 in
  kill)
    pid=$(systemctl show -p MainPID --value spike-host)
    [ "$pid" -gt 0 ] || { echo "spike-host is not running" >&2; exit 1; }
    last=$(sudo cat $dir/last-answer)
    killed=$(now)
    sudo kill -9 "$pid"
    seen=""
    i=0
    while [ $i -lt 6000 ]; do
      if grep -q 'frozen 1' $group/cgroup.events; then seen=$(now); break; fi
      sleep 0.01
      i=$((i + 1))
    done
    echo "{\"last_answer\":\"$last\",\"killed\":\"$killed\",\"frozen_seen\":\"$seen\"}" ;;
  thaw-vm)
    echo 0 | sudo tee $group/aether-vm-$2.service/cgroup.freeze >/dev/null
    sleep 1
    state "$2" ;;
  state) state "$2" ;;
  noconfirm)
    if [ "$2" = on ]; then sudo touch $dir/test-no-confirm; else sudo rm -f $dir/test-no-confirm; sudo systemctl stop spike-freeze.service; fi ;;
  log) sudo cat $dir/freeze.jsonl ;;
  *) echo "usage: b8-host.sh kill|thaw-vm|state|noconfirm|log" >&2; exit 2 ;;
esac
