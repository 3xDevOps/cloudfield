#!/bin/sh
# Runs ON <primary>, spike-serve there and spike-host on <host>, nothing
# else loading the link. B5: what one remote VM costs the primary.
#   idle      spike-serve's CPU and memory over 60 s with 0 and with N idle VMs
#   term      a lossy terminal printing as fast as it can for 30 s
#   home      the VM's file service unit during spike-fsbench
#   git       a commit of <MiB> random bytes in the VM's checkout, its
#             objects fetched across the link (Objects), then index-pack
# Usage: b5.sh idle [N] | term | home | git [MiB] [delays] | disk
set -u
ctl() { sudo /var/lib/aether/spike-bin/spike-primary ctl "$@"; }
pctl() { /var/lib/aether/spike-bin/spike-primary proxyctl "$@"; }
unit() { echo "$(systemctl show -p CPUUsageNSec -p MemoryCurrent -p MemoryPeak "$1" | tr '\n' ' ')"; }
rss() { pid=$(systemctl show -p MainPID --value "$1"); grep -E 'VmRSS|VmHWM' /proc/"$pid"/status | tr -s ' \n' ' '; }
echo "primary: $(nproc) CPUs, $(awk '/MemTotal/{print $2}' /proc/meminfo) KiB"
case $1 in
idle)
  n=${2:-5}
  echo "--- 0 VMs: $(unit spike-serve) $(rss spike-serve)"; sleep 60
  echo "after 60 s: $(unit spike-serve) $(rss spike-serve)"
  for i in $(seq 1 "$n"); do ctl launch "b5-idle-$i" >/dev/null; done
  ctl list | head -c 400; echo
  sleep 10
  echo "--- $n idle VMs: $(unit spike-serve) $(rss spike-serve)"; sleep 60
  echo "after 60 s: $(unit spike-serve) $(rss spike-serve)"
  for i in $(seq 1 "$n"); do ctl destroy "b5-idle-$i" >/dev/null; done
  ;;
term)
  vm=b5-term-$(date +%s)
  ctl launch "$vm" >/dev/null
  echo "before: $(unit spike-serve)"
  ctl b5-term "$vm" 30
  echo "after: $(unit spike-serve) $(rss spike-serve)"
  ctl destroy "$vm" >/dev/null
  ;;
home)
  vm=b5-home-$(date +%s)
  ctl home-start "$vm" -kept >/dev/null
  ctl launch -remote-home "$vm" >/dev/null
  echo "home unit before: $(unit spike-home-"$vm") $(rss spike-home-"$vm")"
  echo "spike-serve before: $(unit spike-serve)"
  ctl b6-bench "$vm" >/dev/null
  echo "home unit after fsbench: $(unit spike-home-"$vm") $(rss spike-home-"$vm")"
  echo "spike-serve after: $(unit spike-serve)"
  echo "home on disk: $(sudo du -sk /var/lib/aether/spike-primary/homes/"$vm")"
  ctl destroy "$vm" >/dev/null; ctl home-stop "$vm" >/dev/null
  ;;
git)
  mib=${2:-1024}
  for delay in $(echo "${3:-0,5,20}" | tr , ' '); do
    pctl delay "$delay" >/dev/null
    sleep 3
    echo "=== delay $delay ms each way; link round trip: $(ctl link-rtt)"
    vm=b5-git-$delay-$(date +%s)
    out=$(ctl b5-launch-git "$vm")
    echo "$out"
    base=$(echo "$out" | sed -n 's/.*"base": *"\([0-9a-f]*\)".*/\1/p')
    echo "before: $(unit spike-serve)"
    ctl b5-git "$vm" "$base" "$mib"
    echo "after: $(unit spike-serve) $(rss spike-serve)"
    ctl destroy "$vm" >/dev/null
  done
  pctl delay 0 >/dev/null
  ;;
disk)
  sudo sh -c 'cd /var/lib/aether/spike-primary; du -sk *; wc -l journal.jsonl; ls homes | wc -l; du -sk tunnel/*.log 2>/dev/null | sort -n | tail -3'
  ;;
esac
