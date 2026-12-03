set -e
d=$(mktemp -d /tmp/lead/scratch/1598r/x.XXXX)
cd $d
git init -q src && git -C src -c user.name=a -c user.email=a@b commit -q --allow-empty -m one
git init -q --bare ws.git
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
echo "== default"
GIT_TRACE2=$d/t1 git -C ws.git fetch --quiet $d/src +HEAD:refs/heads/a
grep -o '"maintenance","run"[^]]*' $d/t1 || grep -c 'maintenance' $d/t1 || true
echo "== maintenance.auto=false via env"
GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=maintenance.auto GIT_CONFIG_VALUE_0=false GIT_TRACE2=$d/t2 git -C ws.git fetch --quiet $d/src +HEAD:refs/heads/b
grep -c 'maintenance' $d/t2 || true
