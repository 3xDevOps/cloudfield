#!/bin/sh
# runs as trial; usage: setup-client.sh <agent: tick|quiet>
set -eu
cd ~
cloudfield link localhost:2222 < /dev/null
mkdir -p ~/demo
cd ~/demo
if [ ! -d .git ]; then
  git init -q -b main
  if [ "$1" = quiet ]; then
    printf '%s\n' 'echo $$ > /tmp/agent.pid' 'exec sleep 1000000' > agent.sh
  else
    printf '%s\n' 'echo $$ > /tmp/agent.pid' 'while :; do date +%s >> /workspace/tick.log; sleep 1; done' > agent.sh
  fi
  git add -A
  git -c user.name=trial -c user.email=trial@example.invalid commit -q -m seed
fi
cloudfield workspace add demo --base main < /dev/null
cloudfield link localhost:2222 --workspace demo --repo "$PWD" < /dev/null
git push -q aether main
cloudfield session "tick" --workspace demo --agent fake < /dev/null
