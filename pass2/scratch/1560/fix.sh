#!/bin/bash
# Replace the four refusal probes' unterminated prefixes with complete frames.
set -e
f=/tmp/wt/1560/internal/sshd/controlsecurity_test.go
for v in secondAlice third refused; do
  sed -i "s|writeControlBytes(t, $v, expandedInfoPrefix())|writeControlBytes(t, $v, expandedInfoPrefix()+\`\"}}\`+\"\\\\n\")|" "$f"
done
