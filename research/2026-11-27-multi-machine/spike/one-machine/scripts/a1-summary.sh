#!/bin/sh
# Runs in the lead's sandbox (or anywhere with the raw files): summarizes
# every A1 run under raw/a1 into one text table per run.
# Usage: a1-summary.sh [raw/a1 directory]   (needs awk, perl)
here=$(cd "$(dirname "$0")" && pwd)
dir=${1:-$here/../raw/a1}
for run in baseline unit-30 unit-60 unit-300 slice-30 slice-60 slice-300 R-slice-300 R-unit-300 C-restart; do
  d=$dir/$run
  [ -d "$d" ] || continue
  froze=$(awk '/ froze /{print $1}' "$d/events.log")
  thawed=$(awk '/ thawed /{print $1}' "$d/events.log")
  echo "=== $run: frozen for $(awk -v a="$froze" -v b="$thawed" 'BEGIN{printf "%.1f", b-a}') s"
  awk '/restarting the server/{a=$1} /restart returned/{printf "server restart took %.1f s (systemctl restart)\n", $1-a}' "$d/events.log"
  awk -v f="$froze" -v t="$thawed" '{split($3,a,"="); if (a[2]>m) m=a[2]; if ($2!="rc=0") bad++; if ($1>=f && $1<=t && a[2]>mf) mf=a[2]} END{printf "control calls (cloudfield sessions every 2 s): %d, failed %d, slowest %.3f s, slowest while frozen %.3f s\n", NR, bad, m, mf}' "$d/control.log"
  echo "freeze flags seen each second (count, slice, then self flag/effective per session):"
  awk '{$1=""; print}' "$d/freeze.log" | uniq -c | sed 's/^/   /'
  for n in S E B BA; do
    id=$(cat "$d/id.$n")
    status=$(awk -v id="$id" '$0 ~ id {f=1} f && /^status/{s=$2} f && /^reason/{$1=""; r=$0} f && /^mode/{print s " (" r " )"; exit}' "$d/final.log")
    ticks=$(grep -c '^tick' "$d/ticks.$n.txt" 2>/dev/null)
    inlog=$(grep -o 'tick [0-9]* ' "$d/agentlog.$n.txt" 2>/dev/null | sort -u | wc -l)
    # largest step of the guest's realtime clock between two ticks, from ticks.log in the checkout
    jump=$(awk '/^tick/{if (p && $3-p>m) m=$3-p; p=$3} END{printf "%.1f", m}' "$d/ticks.$n.txt" 2>/dev/null)
    ssh1=$(awk 'NF==3{n++; if (p && $1-p>g) {g=$1-p; at=$1} p=$1; last=$1} END{printf "lines=%d longest_gap=%.1fs last_line_at=%.1f", n, g, last}' "$d/ssh.$n.1.log" 2>/dev/null)
    ended=$(awk -v n="$n" '$0 ~ "ssh client " n " 1 ended"{print $1}' "$d/events.log")
    clock=$(awk -v n="$n" '$1=="thaw+0" && $2==n {split($3,a,"="); split($4,g,"["); split($6,b,"="); if (g[2]+0>0) printf "%.2f", g[2]-(a[2]+b[2])/2; else printf "no answer"}' "$d/guestclock.log")
    before=$(awk -v n="$n" '$2=="before" && $3==n {print $9}' "$d/state.log")
    atthaw=$(awk -v n="$n" '$2=="before-thaw" && $3==n {print $9}' "$d/state.log")
    after=$(awk -v n="$n" '$2=="thaw+100" && $3==n {print $9}' "$d/state.log")
    final=$(awk -v n="$n" '$2=="thaw+170" && $3==n {print $(NF-2), $(NF-1), $NF}' "$d/state.log")
    echo "$n $id"
    echo "   final status: $status"
    echo "   ticks in the checkout: $ticks of 230; distinct ticks in the server's agent log: $inlog; largest guest-clock step between ticks: ${jump}s"
    echo "   ssh exec client: $ssh1 ended_at=${ended:-not before the run's end} (thaw at $thawed)"
    echo "   guest clock minus host clock right after thaw: $clock s"
    echo "   snapshots the server holds (history=n): before freeze $before, at thaw $atthaw, 100 s after $after; last at +170 s: $final"
  done
  [ -f "$d/attach.S.1.log" ] && awk -v t="$thawed" '{if (p && $1-p>g) g=$1-p; p=$1; if ($1>t) after++} END{printf "S terminal attach (read-only): lines=%d longest_gap=%.1fs lines_after_thaw=%d\n", NR, g, after}' "$d/attach.S.1.log"
  for n in S E B BA; do [ -s "$d/ssh.$n.2.log" ] && awk -v n="$n" 'NF==3{c++} END{printf "%s second ssh client (after restart): lines=%d\n", n, c}' "$d/ssh.$n.2.log"; done
  echo "server log lines in the window (without launch step lines), by message:"
  grep -v 'launch steps\|agent start\|browser.s disk' "$d/journal.log" | sed -E 's/^.*(INFO|WARN|ERROR) //; s/run=[a-z0-9-]+//g; s/vm-run-[a-z0-9]+//g; s/VM run-[a-z0-9]+/VM/g; s/managed-[0-9a-f]+//g; s/took=[0-9.a-zµ]+//; s/(sessions|at_once)=[0-9]+//g' | cut -c1-230 | sort | uniq -c | sort -rn | head -25 | sed 's/^/   /'
  echo
done
