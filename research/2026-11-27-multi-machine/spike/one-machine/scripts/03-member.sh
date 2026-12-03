#!/bin/sh
# Runs ON the track A machine as user cf (sh 03-member.sh), after
# 02-install.sh. Makes an SSH key that stays on the machine, links the
# client to the server on localhost (the first link becomes the super
# admin), creates the workspace "demo" and pushes a small test repository.
set -eu
[ -f "$HOME/.ssh/id_ed25519" ] || ssh-keygen -q -t ed25519 -N '' -f "$HOME/.ssh/id_ed25519"
git config --global user.name "Spike Tester"
git config --global user.email "tester@example.invalid"
git config --global init.defaultBranch main
cloudfield link 127.0.0.1:2222 --name spike
repo=$HOME/demo
if [ ! -d "$repo/.git" ]; then
  mkdir -p "$repo"
  cp /tmp/spike-agent.sh "$repo/agent.sh"
  echo "# spike test repository" > "$repo/README.md"
  git -C "$repo" init -q
  git -C "$repo" add -A
  git -C "$repo" commit -q -m seed
fi
cloudfield workspace add demo --base main || true
cloudfield link 127.0.0.1:2222 --workspace demo --repo "$repo"
git -C "$repo" push aether main
cloudfield status
