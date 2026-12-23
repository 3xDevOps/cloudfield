#!/bin/sh
# First program of both guests; job= on the kernel command line says which one this is.
mount -t proc none /proc
mount -t sysfs none /sys
mkdir -p /dev/pts /dev/shm
mount -t devpts -o ptmxmode=666,mode=620,gid=5 none /dev/pts
mount -t tmpfs none /dev/shm
for d in /workspace /tmp /root /run; do mount -t tmpfs none $d; done
chmod 1777 /tmp /dev/shm
ip link set lo up
export PATH=/usr/local/bin:/usr/bin:/bin HOME=/root SHELL=/bin/bash TERM=xterm-256color LANG=C.UTF-8
mkdir -p /root/.codex /root/.omp/agent
cat > /root/.codex/config.toml <<'T'
model="mock-1"
model_provider="m"
[model_providers.m]
name="m"
base_url="http://127.0.0.1:18923/v1"
wire_api="responses"
env_key="MOCK_KEY"
[features]
plugins=false
T
cat > /root/.omp/agent/models.yml <<'T'
providers:
  m:
    baseUrl: http://127.0.0.1:18923/v1
    api: openai-completions
    apiKey: x
    models:
      - id: mock-1
        name: mock-1
        contextWindow: 100000
        maxTokens: 1000
T
chown -R 1000:1000 /root /workspace
[ "$job" = serve ] && exec /rx --serve
mount -t binfmt_misc none /proc/sys/fs/binfmt_misc
case $job in
claude) export ANTHROPIC_API_KEY=x ANTHROPIC_BASE_URL=http://127.0.0.1:18923 CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 DISABLE_AUTOUPDATER=1
  exec /rx --agent /opt/agent/claude -p run --permission-mode bypassPermissions;;
codex) export MOCK_KEY=x
  exec /rx --agent /opt/agent/bin/codex exec --skip-git-repo-check --dangerously-bypass-approvals-and-sandbox run;;
omp) exec /rx --agent /opt/agent/omp -p --provider m --model mock-1 --yolo run;;
esac
