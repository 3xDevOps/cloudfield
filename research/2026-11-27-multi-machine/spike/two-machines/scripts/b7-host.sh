#!/bin/sh
# Runs ON <host>, as a user with sudo, with spike-host running. B7's steps
# on the host; every time is this machine's clock.
#   b7-host.sh power                what suspend this machine offers
#   b7-host.sh sampler <seconds>    a unit outside aether.slice that logs each
#                                   change, every 10 ms, of the group's
#                                   "frozen" and cgroup.freeze and of b7-x's
#                                   "frozen"
#   b7-host.sh suspend <s> hook|nohook
#                                   the stand-in for a suspend: with "hook",
#                                   first what a system-sleep hook would run
#                                   (spike-host freeze-group); then SIGSTOP of
#                                   the agent and every process of the VMs,
#                                   <s> seconds, SIGCONT. The clock is not
#                                   changed: the machine is shared.
#   b7-host.sh state <vm>...        the group's, and each VM unit's, state
#   b7-host.sh log                  the sampler's log and the freeze log
set -eu
dir=/var/lib/aether/spike-host
group=/sys/fs/cgroup/aether.slice
now() { date -u +%H:%M:%S.%N | cut -c1-12; }
case $1 in
  power)
    echo "state: $(cat /sys/power/state 2>&1); mem_sleep: $(cat /sys/power/mem_sleep 2>&1)"
    echo "can suspend: $(busctl call org.freedesktop.login1 /org/freedesktop/login1 org.freedesktop.login1.Manager CanSuspend 2>&1)" ;;
  sampler)
    sudo systemctl stop spike-b7-sampler 2>/dev/null || true
    sudo rm -f $dir/b7-sampler.log
    sudo systemd-run --quiet --collect --unit=spike-b7-sampler sh -c "end=\$((\$(date +%s) + $2)); last=; while [ \$(date +%s) -lt \$end ]; do f=\"\$(grep frozen $group/cgroup.events) freeze=\$(cat $group/cgroup.freeze) x:\$(grep frozen $group/aether-vm-b7-x.service/cgroup.events 2>/dev/null || echo gone)\"; if [ \"\$f\" != \"\$last\" ]; then echo \"\$(date -u +%H:%M:%S.%N | cut -c1-12) \$f\" >> $dir/b7-sampler.log; last=\$f; fi; sleep 0.01; done"
    echo "sampler for $2 s" ;;
  suspend)
    if [ "$3" = hook ]; then
      echo "$(now) hook: spike-host freeze-group"
      sudo /var/lib/aether/spike-bin/spike-host freeze-group || echo "freeze-group failed: $?"
    fi
    pids="$(systemctl show -p MainPID --value spike-host) $(sudo cat $(sudo find $group -name cgroup.procs) | tr '\n' ' ')"
    echo "$(now) SIGSTOP $(echo $pids | wc -w) processes"
    sudo kill -STOP $pids
    sleep "$2"
    sudo kill -CONT $pids
    echo "$(now) SIGCONT" ;;
  state)
    shift
    echo "$(now) group: $(tr '\n' ' ' <$group/cgroup.events) freeze=$(cat $group/cgroup.freeze)"
    for vm in "$@"; do
      u=aether-vm-$vm.service
      echo "  $vm: unit $(systemctl show -p ActiveState --value $u); $( [ -d $group/$u ] && tr '\n' ' ' <$group/$u/cgroup.events || echo 'no cgroup')"
    done ;;
  journal)
    sudo journalctl -u "${4:-spike-host}" -o short-iso-precise --since "$2" --until "$3" --no-pager | cut -d" " -f1,4- | sed -E "s/[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+/<addr>/g" ;;
  freeze)
    echo "$(now) spike-host freeze-group"
    sudo /var/lib/aether/spike-bin/spike-host freeze-group ;;
  cgkill)
    echo "$(now) kill every process of $2 through cgroup.kill"
    echo 1 | sudo tee $group/aether-vm-$2.service/cgroup.kill >/dev/null
    sleep 3 ;;
  log)
    echo "--- sampler"; sudo cat $dir/b7-sampler.log
    echo "--- freeze log (last 8)"; sudo tail -n 8 $dir/freeze.jsonl ;;
  *) echo "usage: b7-host.sh power|sampler|suspend|state|log" >&2; exit 2 ;;
esac
