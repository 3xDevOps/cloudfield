#!/bin/sh
# A4. Runs where the home is: cut-at-window.sh <claude|codex> <home> <log>.
# Waits (up to WINDOW_TIMEOUT seconds, default 120) for the refresh window
# to open, then runs the "cut the link now" hook, holds the cut for
# CUT_SECONDS (default 5) and runs the heal hook. Every step goes to <log>
# with the clock.
#   TRIGGER_CMD  exits 0 once the window is open. Default: Claude Code's
#                refresh lock directory exists (it is made before the token
#                request and removed after the login is written: A3), or for
#                Codex its temp login file exists (Codex takes no lock a
#                file shows before the request: A3, so the cut lands at the
#                write, not before the request)
#   CUT_CMD      the hook; for track B's link: ssh to <primary> and run
#                `sh scripts/fault.sh cut` there
#   HEAL_CMD     the heal; for track B's link: `sh scripts/fault.sh heal`
set -u
agent=$1; home=$2; log=$3
: "${CUT_CMD:?CUT_CMD: the command that cuts the link now}"
: "${HEAL_CMD:?HEAL_CMD: the command that heals it}"
case $agent in
claude) default_trigger="test -d '$home/.claude/.oauth_refresh.lock'" ;;
codex) default_trigger="ls '$home/.codex/' | grep -q '^\.auth-'" ;;
esac
trigger=${TRIGGER_CMD:-$default_trigger}
now() { date +%s.%N; }
end=$(( $(date +%s) + ${WINDOW_TIMEOUT:-120} ))
until sh -c "$trigger" 2>/dev/null; do
  if [ "$(date +%s)" -ge "$end" ]; then echo "$(now) window never opened: $trigger" >> "$log"; exit 1; fi
  sleep 0.02
done
echo "$(now) window open: $trigger" >> "$log"
sh -c "$CUT_CMD" >> "$log" 2>&1
echo "$(now) cut: $CUT_CMD exit=$?" >> "$log"
sleep "${CUT_SECONDS:-5}"
sh -c "$HEAL_CMD" >> "$log" 2>&1
echo "$(now) healed: $HEAL_CMD exit=$?" >> "$log"
