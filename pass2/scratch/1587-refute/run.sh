set -e
W=/tmp/wt/1587-refute
[ -d $W ] || git -C /workspace worktree add --detach $W origin/main >/dev/null 2>&1
cd $W/internal/edge/agent
git checkout -q -- .
sed -i '287s/^\ta.mu.Unlock()$/\ta.mu.Unlock()\n\ttime.Sleep(time.Millisecond)/' relayed_test.go
sed -n 285,290p relayed_test.go
GOFLAGS=-p=2 go test -c -o /tmp/lead/scratch/1587-refute/old.test . 
/tmp/lead/scratch/1587-refute/old.test -test.run '^TestCarriedEndsAGraceThatFired$' -test.count=10 2>&1 | grep -c "FAIL: TestCarried" || true
git checkout -q -- .
git apply /tmp/lead/scratch/1587/fix.diff
sed -i '288s/^\ta.mu.Unlock()$/\ta.mu.Unlock()\n\ttime.Sleep(time.Millisecond)/' relayed_test.go
sed -n 285,291p relayed_test.go
GOFLAGS=-p=2 go test -c -o /tmp/lead/scratch/1587-refute/new.test .
/tmp/lead/scratch/1587-refute/new.test -test.run '^TestCarriedEndsAGraceThatFired$' -test.count=10 2>&1 | tail -2
sed -i 's/\t\tif a.grace != t {/\t\tif false \&\& a.grace != t {/' relay.go
grep -n "false &&" relay.go
GOFLAGS=-p=2 go test -c -o /tmp/lead/scratch/1587-refute/mut.test .
/tmp/lead/scratch/1587-refute/mut.test -test.run '^TestCarriedEndsAGraceThatFired$' -test.count=5 2>&1 | grep -c "FAIL: TestCarried" || true
git checkout -q -- .
