#!/bin/sh
# Runs ON the track A machine as root (sudo sh 04-mock-home.sh), after
# 03-member.sh. Puts the ACP mock agent into every member home at
# ~/.local/bin/acp-mock, owned as the home is, where the server's
# agent-definitions for claude and codex look for it.
set -eu
for home in /var/lib/aether/homes/*/; do
  owner=$(stat -c %u:%g "$home")
  mkdir -p "$home.local/bin"
  install -m 0755 /var/lib/aether/build/cloudfield/dist/acp-mock "$home.local/bin/acp-mock"
  chown -R "$owner" "$home.local"
  ls -ln "$home.local/bin"
done
