#!/bin/sh
# A4, the Refresh gate, one command. NOT RUN: it needs a spare login.
# Runs ON the primary of a machine pair, as a user with sudo whose
# `cloudfield` client is linked as the member whose home holds the spare
# login, with this directory copied beside it:
#   AGENT=claude MEMBER_HOME=/var/lib/aether/homes/<member id> \
#   CUT_CMD='<cut the link now>' HEAL_CMD='<heal it>' sh refresh-gate.sh
# Optional: CUT_SECONDS (5), PLACE_A / PLACE_B (extra `cloudfield session`
# arguments that put session A and session B on the two machines; empty
# runs both wherever the server places them), OUT (./refresh-gate-out).
#
# 1. Records the login's digest (check-login.py; no token is printed).
# 2. Makes the login due for a refresh (force-window.py).
# 3. Starts cut-at-window.sh, which runs CUT_CMD the moment the agent's
#    refresh window opens and HEAL_CMD CUT_SECONDS later.
# 4. Starts two Enhanced sessions of AGENT at once, A and B, each asked for
#    one word, so both agents start on the expired login together.
# 5. Waits until neither is Working (10 minutes at most).
# 6. Checks the login file again: parses, has its fields, changed or not,
#    what a cut left beside it.
# 7. Starts session C with the same request: the login still works only if
#    C's turn ends with the word and no sign-in error.
# Verdict: pass when 6 and 7 hold and neither A nor B shows a sign-in
# error. Enhanced, not Background: a Background session over ACP does not
# end in a session VM today (issue #1496).
set -u
here=$(cd "$(dirname "$0")" && pwd)
: "${AGENT:?AGENT: claude or codex}"
: "${MEMBER_HOME:?MEMBER_HOME: the member home that holds the spare login}"
: "${CUT_CMD:?CUT_CMD}" "${HEAL_CMD:?HEAL_CMD}"
out=${OUT:-$PWD/refresh-gate-out}
mkdir -p "$out"
now() { date +%s.%N; }
log() { echo "$(now) $*" | tee -a "$out/events.log"; }
ask='Reply with the single word ok and nothing else.'
signin='sign in\|signed out\|log in\|login\|invalid_grant\|401\|refresh token'

before=$(sudo python3 -I "$here/check-login.py" "$AGENT" "$MEMBER_HOME" | tee "$out/login-before.txt" | sed -n 's/.*sha256 \([0-9a-f]*\).*/\1/p')
[ -n "$before" ] || { log "no readable login in $MEMBER_HOME"; exit 2; }
sudo python3 -I "$here/force-window.py" "$AGENT" "$MEMBER_HOME" | tee -a "$out/events.log"
sudo env CUT_CMD="$CUT_CMD" HEAL_CMD="$HEAL_CMD" CUT_SECONDS="${CUT_SECONDS:-5}" sh "$here/cut-at-window.sh" "$AGENT" "$MEMBER_HOME" "$out/cut.log" &
cutter=$!
# shellcheck disable=SC2086
cloudfield session "$ask" --agent "$AGENT" --mode enhanced ${PLACE_A:-} 2>&1 | tee "$out/launch.A.txt" | sed -n 's/^session \(run-[a-z0-9]*\).*/\1/p' > "$out/id.A" &
launch_a=$!
# shellcheck disable=SC2086
cloudfield session "$ask" --agent "$AGENT" --mode enhanced ${PLACE_B:-} 2>&1 | tee "$out/launch.B.txt" | sed -n 's/^session \(run-[a-z0-9]*\).*/\1/p' > "$out/id.B"
wait $!
wait "$launch_a"
sleep 1
for n in A B; do
  [ -s "$out/id.$n" ] || { log "REFRESH GATE: fail, session $n did not start: $(cat "$out/launch.$n.txt")"; exit 1; }
done
log "launched A=$(cat "$out/id.A") B=$(cat "$out/id.B")"
unobserved=
settle() { # name: wait until the session is no longer Working; records what could not be observed
  w=0
  while cloudfield sessions "$(cat "$out/id.$1")" 2>/dev/null | grep -q '^status *Working'; do
    sleep 5; w=$((w + 5)); [ $w -ge 600 ] && break
  done
  cloudfield sessions "$(cat "$out/id.$1")" > "$out/status.$1.txt" 2>&1 || { log "$1: cloudfield sessions failed: $(cat "$out/status.$1.txt")"; unobserved="$unobserved $1 (status unreadable)"; }
  [ $w -lt 600 ] || { log "$1 was still Working after 600 s"; unobserved="$unobserved $1 (still Working after 600 s)"; }
  cloudfield logs "$(cat "$out/id.$1")" > "$out/log.$1.txt" 2>&1
  log "$1 settled: $(sed -n 's/^status *//p' "$out/status.$1.txt") $(sed -n 's/^reason *//p' "$out/status.$1.txt")"
}
settle A
settle B
wait "$cutter"
cut_ok=$?
cat "$out/cut.log"
grep -q 'cut: .* exit=0$' "$out/cut.log" && grep -q 'healed: .* exit=0$' "$out/cut.log" || cut_ok=1
sudo python3 -I "$here/check-login.py" "$AGENT" "$MEMBER_HOME" "$before" > "$out/login-after.txt"
file_ok=$?
cat "$out/login-after.txt"
cloudfield session "$ask" --agent "$AGENT" --mode enhanced ${PLACE_A:-} 2>&1 | tee "$out/launch.C.txt" | sed -n 's/^session \(run-[a-z0-9]*\).*/\1/p' > "$out/id.C"
settle C
c_ok=1
grep -qi '^assistant:.*\bok\b' "$out/log.C.txt" && ! grep -qi "$signin" "$out/status.C.txt" && c_ok=0
ab_ok=0
for n in A B; do grep -qi "$signin" "$out/status.$n.txt" "$out/log.$n.txt" && ab_ok=1 && log "$n shows a sign-in error"; done
for n in A B C; do cloudfield kill "$(cat "$out/id.$n")" >> "$out/kill.log" 2>&1; done
for n in A B; do [ -s "$out/log.$n.txt" ] || unobserved="$unobserved $n (empty log)"; done
if [ -n "$unobserved" ]; then log "REFRESH GATE: fail, not observed to finish:$unobserved"; exit 1; fi
if [ "$cut_ok" != 0 ]; then log "REFRESH GATE: not run, the cut did not happen (see $out/cut.log)"; exit 1; fi
if [ "$file_ok" = 0 ] && [ "$c_ok" = 0 ] && [ "$ab_ok" = 0 ]; then log "REFRESH GATE: pass"; else log "REFRESH GATE: fail (login file ok=$((1 - file_ok)), C answered=$((1 - c_ok)), A and B free of sign-in errors=$((1 - ab_ok)))"; exit 1; fi
