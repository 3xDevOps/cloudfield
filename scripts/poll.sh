#!/bin/sh
# Polls the head session's wait until it is no longer pending (at most 12 minutes).
R=/tmp/cfv-zaU3od H=/tmp/wt-head/.agents/skills/verify-cloudfield/control-cloudfield
export PATH=$HOME/.bun/bin:$PATH
for i in $(seq 1 48); do
  line=$("$H" cli "$R" -- cloudfield sessions run-tdfq6q13gt 2>&1 | grep '^until')
  echo "$(date -u +%H:%M:%SZ) $line"
  case "$line" in *pending*) sleep 15 ;; *) exit 0 ;; esac
done
