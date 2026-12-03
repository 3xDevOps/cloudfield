#!/bin/sh
# Runs ON the track A machine as root (sudo sh 02-install.sh), after
# 01-build.sh. Installs a real Cloudfield server for session VMs from the
# binaries built there, with the repository's mock agents as its agents:
#   fake    Standard and Background: runs agent.sh from the session's checkout
#   claude  Enhanced: the ACP mock (internal/acphost/acpmock/agent) stands in
#           for Claude Code's adapter, as internal/scheduler/kvm_test.go does
#   codex   Enhanced and Background over ACP: the same mock with its codex fixture
# Then links user cf as the first member (the super admin) with a key made
# on the machine, and creates the test workspace "demo" from a repository
# made here.
set -eu
defs='{"fake":{"TUIArgs":["sh","/workspace/agent.sh","{task}"],"HeadlessArgs":["sh","/workspace/agent.sh","{task}"]},"claude":{"ACPArgs":["sh","-c","exec \"$HOME/.local/bin/acp-mock\""]},"codex":{"ACPArgs":["sh","-c","exec \"$HOME/.local/bin/acp-mock\" codex"]}}'
cloudfield-server install --session-runtime vm --agent-update=false --agent-definitions "$defs"
systemctl daemon-reload
systemctl enable --now aether-server
sleep 5
systemctl is-active aether-server
cat /etc/aether/server.conf
