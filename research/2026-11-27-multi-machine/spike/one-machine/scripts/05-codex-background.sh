#!/bin/sh
# Runs ON the track A machine as root (sudo sh 05-codex-background.sh).
# Makes a Background session of "codex" run over ACP with the mock, the
# one-shot session that has an agent bridge: the server takes that path only
# when it finds the agent's CLI and its ACP server in ~/.local/bin of the
# home (scheduler.backgroundACP), so a stub `codex` goes beside acp-mock and
# the definition names both. Restarts the server to apply.
set -eu
defs='{"fake":{"TUIArgs":["sh","/workspace/agent.sh","{task}"],"HeadlessArgs":["sh","/workspace/agent.sh","{task}"]},"claude":{"ACPArgs":["sh","-c","exec \"$HOME/.local/bin/acp-mock\""]},"codex":{"TUIArgs":["codex","{task}"],"HeadlessArgs":["codex","exec","{task}"],"ACPArgs":["acp-mock","codex"]}}'
for home in /var/lib/aether/homes/*/; do
  owner=$(stat -c %u:%g "$home")
  printf '#!/bin/sh\necho "stub codex: the spike runs codex only over ACP"\nexit 1\n' > "$home.local/bin/codex"
  chmod 0755 "$home.local/bin/codex"
  chown -R "$owner" "$home.local"
  ls -ln "$home.local/bin"
done
aether-server config set agent-definitions "$defs"
systemctl restart aether-server
sleep 3
systemctl is-active aether-server
