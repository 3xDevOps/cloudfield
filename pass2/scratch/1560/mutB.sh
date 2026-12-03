#!/bin/bash
# $1 = held  : drop the per-member check;  $1 = cap : raise the two-slot cap to three
set -e
f=/tmp/wt/1560/internal/sshd/control.go
git -C /tmp/wt/1560 checkout internal/sshd/control.go
case $1 in
held) sed -i 's/if _, held := s.controlFrames\[member\]; held || len(s.controlFrames) >= 2 {/if len(s.controlFrames) >= 2 {/' "$f" ;;
cap)  sed -i 's/len(s.controlFrames) >= 2 {/len(s.controlFrames) >= 3 {/' "$f" ;;
esac
git -C /tmp/wt/1560 diff --stat internal/sshd/control.go
