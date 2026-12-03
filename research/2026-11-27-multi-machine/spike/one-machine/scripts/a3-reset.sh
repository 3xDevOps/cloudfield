#!/bin/sh
# A3. Runs ON the track A machine as user cf (h.sh -u a3-reset.sh <agent>).
# Stops the mock model (it restarts with the next a3-trace.sh) and removes
# the agent's state from its scratch home, keeping the installed binary, so
# the next trace sees a first start again. Old traces move to ~/a3/old-<time>.
set -u
A=$HOME/a3
pid=$(ss -ltnp 'sport = :18080' 2>/dev/null | sed -n 's/.*pid=\([0-9]*\).*/\1/p' | head -1)
[ -n "$pid" ] && kill "$pid"
H=$A/home-$1
case $1 in
claude) rm -rf "$H/.claude" "$H/.claude.json" "$H/.claude.json.backup" "$H/.cache" "$H/.config" ;;
codex) rm -rf "$H/.codex" ;;
opencode) rm -rf "$H/.local/share/opencode" "$H/.local/state" "$H/.cache" ;;
esac
[ -d "$A/out" ] && mv "$A/out" "$A/old-$(date +%s)"
ls -la "$H"
