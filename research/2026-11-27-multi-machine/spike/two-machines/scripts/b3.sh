#!/bin/sh
# Runs ON <primary>, with spike-serve there and spike-host (restarted when it
# dies) on <host>. B3: for each operation, a clean run sets its length, then
# the link is cut (3 s) or the host agent kills itself (SIGKILL) at six
# points of it; each run checks what came back, what the primary did, and
# the end state. Results append to /var/lib/aether/spike-out/b3.jsonl.
#   b3.sh start [op,op,..] [mode,mode]   run as the unit spike-b3
#   b3.sh status | result
set -eu
case ${1:-} in
  start)
    sudo systemctl reset-failed spike-b3 2>/dev/null || true
    sudo systemd-run --quiet --collect --unit=spike-b3 /bin/sh -c "
      for op in $(echo ${2:-create,boot,save,restore} | tr , " "); do for mode in $(echo ${3:-cut,kill} | tr , " "); do
        /var/lib/aether/spike-bin/spike-primary ctl b3 -op \$op -mode \$mode
      done; done" ;;
  status) systemctl is-active spike-b3 || true; sudo journalctl -u spike-b3 --no-pager -n "${2:-20}" -o cat ;;
  result) sudo cat /var/lib/aether/spike-out/b3.jsonl ;;
  *) echo "usage: b3.sh start|status|result" >&2; exit 2 ;;
esac
