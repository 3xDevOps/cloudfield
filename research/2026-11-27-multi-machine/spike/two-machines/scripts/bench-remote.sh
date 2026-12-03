#!/bin/sh
# Runs ON <primary>, with spike-proxy running there and spike-host running
# on <host>. B1's remote half: one round per added delay (ms each way).
#   bench-remote.sh start [delays] [launches]   start the unit spike-bench
#   bench-remote.sh status                      is it running; last log lines
#   bench-remote.sh result                      print the result file
set -eu
bin=/var/lib/aether/spike-bin
out=/var/lib/aether/spike-out
case ${1:-} in
  start)
    sudo mkdir -p "$out"
    sudo systemd-run --quiet --collect --unit=spike-bench "$bin/spike-primary" bench-remote --dir /var/lib/aether/spike-primary \
      --delays "${2:-0,5,20,50}" --launches "${3:-6}" --out "$out/bench-remote.json" ;;
  status) systemctl is-active spike-bench || true; sudo journalctl -u spike-bench --no-pager -n "${2:-15}" -o cat ;;
  result) sudo cat "$out/bench-remote.json" ;;
  *) echo "usage: bench-remote.sh start|status|result" >&2; exit 2 ;;
esac
