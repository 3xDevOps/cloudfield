#!/bin/sh
# Runs ON <primary>. B6's Refresh gate with stand-in writers
# (spike-writer; locking as track A's A3 traced each agent). For each mode,
# two cases, the homes served by the primary with request ids and kept
# results:
#   one-vm  two writers in one VM, on its home (one guest kernel)
#   two-vm  one writer in each of two VMs whose homes are the same
#           directory on the primary (the shared login)
# Each writer adds 1 to the counter in /root/login/auth.json N times; a
# reader in each VM checks the file is valid JSON every 2 ms. The link is
# cut ("cut the link now": proxyctl cut) for 3 s, 2 s after the start.
# Expected final counter: 2 N. Usage: b6-refresh.sh [modes] [N]
set -u
ctl() { sudo /var/lib/aether/spike-bin/spike-primary ctl "$@"; }
pctl() { /var/lib/aether/spike-bin/spike-primary proxyctl "$@"; }
n=${2:-300}
start_writer() { # vm id
  ctl exec "$1" "mkdir -p /root/login; setsid nohup /root/spike-writer -mode $mode -file /root/login/auth.json -id $2 -n $n >/tmp/w-$2.out 2>&1 </dev/null & setsid nohup /root/spike-writer -mode $mode -file /root/login/auth.json -id r$2 -read 25s >/tmp/r-$2.out 2>&1 </dev/null & echo started $2"
}
wait_out() { # vm file
  for _ in $(seq 1 90); do
    out=$(ctl exec "$1" "cat $2 2>/dev/null" | grep '^{')
    [ -n "$out" ] && { echo "$out"; return; }
    sleep 2
  done
  echo "no result in $2 after 180 s"
}
for mode in $(echo "${1:-claude,codex,opencode}" | tr , ' '); do
  for case in one-vm two-vm; do
    ts=$(date +%s)
    a=b6r-$mode-a-$ts
    b=b6r-$mode-b-$ts
    echo "=== $mode $case, $n each"
    if [ $case = one-vm ]; then
      ctl home-start "$a" -kept >/dev/null
      ctl launch -remote-home "$a" >/dev/null
      sleep 1
      start_writer "$a" A
      start_writer "$a" B
    else
      ctl home-start "$a" -kept -shared "$mode-$ts" >/dev/null
      ctl home-start "$b" -kept -shared "$mode-$ts" >/dev/null
      ctl launch -remote-home "$a" >/dev/null
      ctl launch -remote-home "$b" >/dev/null
      ctl exec "$a" "mkdir -p /root/login" >/dev/null
      start_writer "$a" A &
      start_writer "$b" B
      wait
    fi
    sleep 2
    pctl cut >/dev/null; echo "cut $(date +%T.%N | cut -c1-12)"
    sleep 3
    pctl heal >/dev/null; echo "healed $(date +%T.%N | cut -c1-12)"
    vb=$a; [ $case = two-vm ] && vb=$b
    wait_out "$a" /tmp/w-A.out
    wait_out "$vb" /tmp/w-B.out
    wait_out "$a" /tmp/r-A.out
    wait_out "$vb" /tmp/r-B.out
    echo "final in VM a: $(ctl exec "$a" 'cat /root/login/auth.json; echo; ls -a /root/login | tr "\n" " "' | head -2 | tr '\n' ' ')"
    ctl destroy "$a" >/dev/null; ctl home-stop "$a" >/dev/null
    if [ $case = two-vm ]; then ctl destroy "$b" >/dev/null; ctl home-stop "$b" >/dev/null; fi
  done
done
