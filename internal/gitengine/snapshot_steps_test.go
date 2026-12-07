package gitengine

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitview"
)

// batchWrapper makes e start git through a script that logs every call's
// arguments to <dir>/calls. It numbers each staging batch, keeps its input
// as <dir>/in.<n> and logs "<n> <paths> <exit code>" to <dir>/batches. With
// <dir>/swap present, the first batch runs it with sh before git starts;
// with <dir>/slow.<n> present, batch n sleeps instead of running git, and
// with <dir>/pace present, every batch first sleeps the seconds it holds.
// With <dir>/hold present, git add creates <dir>/adding and sleeps
// instead, and with <dir>/holdtree present, git write-tree sleeps instead.
// With <dir>/stream present, git ls-files -z -s holds its output open
// after writing it, until <dir>/go exists or 10 s pass, which it marks
// with <dir>/late.
func batchWrapper(t *testing.T, e *Engine) string {
	t.Helper()
	dir := t.TempDir()
	real, err := exec.LookPath(e.cfg.GitPath)
	if err != nil {
		t.Fatal(err)
	}
	self, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	useGitWrapper(t, e, filepath.Join(dir, "git"), fmt.Sprintf(`d=%q
echo "$*" >> "$d/calls"
case " $* " in
*" add -A"*) [ -e "$d/hold" ] && : > "$d/adding" && exec /bin/sleep 60 ;;
*" write-tree"*) [ -e "$d/holdtree" ] && exec /bin/sleep 60 ;;
*" ls-files -z -s"*)
	if [ "$1" != %[2]s ] && [ -e "$d/stream" ]; then
		%[4]q "$@"
		rc=$?
		PATH=/usr/bin:/bin
		i=0
		while [ ! -e "$d/go" ] && [ $i -lt 100 ]; do sleep 0.1; i=$((i+1)); done
		[ -e "$d/go" ] || : > "$d/late"
		exit $rc
	fi ;;
*" update-index --add --remove --ignore-skip-worktree-entries -z --stdin"*)
	p=$PATH
	PATH=/usr/bin:/bin
	n=$(( $(cat "$d/count" 2>/dev/null || echo 0) + 1 ))
	echo $n > "$d/count"
	cat > "$d/in.$n"
	[ -e "$d/swap" ] && mv "$d/swap" "$d/swapped" && sh "$d/swapped"
	[ -e "$d/slow.$n" ] && exec sleep 60
	[ -e "$d/pace" ] && sleep "$(cat "$d/pace")"
	PATH=$p
	if [ "$1" = %[2]s ]; then %[3]q "$@" < "$d/in.$n"; else %[4]q "$@" < "$d/in.$n"; fi
	rc=$?
	PATH=/usr/bin:/bin
	echo "$n $(tr -cd '\000' < "$d/in.$n" | wc -c) $rc" >> "$d/batches"
	exit $rc ;;
esac`, dir, gitview.Command, self, real))
	return dir
}

// batch is one staging batch the wrapper ran to its end.
type batch struct {
	n, paths, code int
}

func batchesRun(t *testing.T, dir string) []batch {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "batches"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []batch
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		var b batch
		if _, err = fmt.Sscan(line, &b.n, &b.paths, &b.code); err != nil {
			t.Fatalf("batch log line %q: %v", line, err)
		}
		out = append(out, b)
	}
	return out
}

// batchesStarted is how many staging batches the wrapper started.
func batchesStarted(t *testing.T, dir string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "count"))
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func batchPaths(t *testing.T, dir string, n int) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "in."+strconv.Itoa(n)))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
}

func calls(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

// copyIndex copies the run's staging index beside it, for plainTree.
func copyIndex(t *testing.T, e *Engine, run domain.RunID) string {
	t.Helper()
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(store, "index"))
	if err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(store, "plain-index")
	if err = os.WriteFile(plain, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return plain
}

// plainTree is the tree one git add -A over index writes, as staging did
// before it went in batches.
func plainTree(t *testing.T, e *Engine, checkout, index string) string {
	t.Helper()
	if _, _, err := e.gitStaged(t.Context(), checkout, index, 0, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	tree, _, err := e.gitStaged(t.Context(), checkout, index, 256, "write-tree")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(tree)
}

// writeOld writes a file whose modification time is an hour old, so the
// staging index never takes it as written in the second it was.
func writeOld(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

func snapshotOnce(t *testing.T, e *Engine, run domain.RunID, checkout string) (string, error) {
	t.Helper()
	return e.writeWatchSnapshot(t.Context(), run, checkout, "", func(string) error { return nil })
}

func nestedRepo(t *testing.T, dir, content string) {
	t.Helper()
	writeGitFile(t, filepath.Join(dir, "inner.txt"), content)
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		gitFileTest(t, dir, "init", "-q")
	}
	gitFileTest(t, dir, "add", "inner.txt")
	gitFileTest(t, dir, "-c", "user.name=T", "-c", "user.email=t@example.test", "commit", "-q", "-m", content)
}

// Staging in batches, then one git add -A, writes the same tree as git add
// -A alone, whatever the checkout holds, and also when paths change kind
// or vanish between the listing and their batch.
func TestStagingInBatchesWritesTheTreeGitAddWould(t *testing.T) {
	run := domain.RunID("run-batches")
	e, checkout := gitFilesCheckout(t, "ws-batches", run)
	at := func(name string) string { return filepath.Join(checkout, name) }
	for _, name := range []string{"gone.txt", "old.txt", "run.sh", "tolink.txt", "swap/f", "swap/d/x"} {
		writeOld(t, at(name), []byte(name+"\n"))
	}
	nestedRepo(t, at("module"), "one")
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}

	writeOld(t, at(".gitignore"), []byte("*.log\nbuild/\n!keep.log\n"))
	for _, name := range []string{"a.log", "keep.log", "build/out.txt"} {
		writeOld(t, at(name), []byte(name+"\n"))
	}
	for i := range 1500 {
		writeOld(t, at(fmt.Sprintf("bulk/%d/f%d.txt", i%30, i)), []byte(strconv.Itoa(i)+"\n"))
	}
	for i := range 2 {
		writeOld(t, at(fmt.Sprintf("big%d.bin", i)), bytes.Repeat([]byte{byte('a' + i)}, 9<<20))
	}
	for _, name := range []string{"odd/new\nline.txt", "odd/tab\tname", "odd/quote\"q", "odd/back\\slash",
		"odd/star*?[x]", "odd/\xff\xfe.bin", "odd/-dash", "odd/:(literal)x", "odd/ space ", "vanish.txt", "newkind.txt"} {
		writeOld(t, at(name), []byte("odd\n"))
	}
	if err := os.Remove(at("gone.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(at("renamed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(at("old.txt"), at("renamed/new.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(at("run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(at("tolink.txt")); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"tolink.txt": "file.txt", "link": "renamed/new.txt"} {
		if err := os.Symlink(target, at(link)); err != nil {
			t.Fatal(err)
		}
	}
	nestedRepo(t, at("module"), "two")
	nestedRepo(t, at("fresh"), "fresh")
	writeOld(t, at("swap/f"), []byte("changed\n"))
	writeOld(t, at("swap/d/x"), []byte("changed\n"))

	dir := batchWrapper(t, e)
	writeGitFile(t, filepath.Join(dir, "swap"), fmt.Sprintf(
		"rm %[1]s/swap/f && mkdir %[1]s/swap/f && echo in > %[1]s/swap/f/inner\n"+
			"rm -r %[1]s/swap/d && echo file > %[1]s/swap/d\nrm %[1]s/vanish.txt\n"+
			"rm %[1]s/newkind.txt && mkdir %[1]s/newkind.txt && echo in > %[1]s/newkind.txt/inner\n", checkout))
	plain := copyIndex(t, e, run)
	tree, err := snapshotOnce(t, e, run, checkout)
	if err != nil {
		t.Fatal(err)
	}
	if want := plainTree(t, e, checkout, plain); tree != want {
		t.Fatalf("tree staged in batches = %s, want %s, the tree of git add -A alone", tree, want)
	}
	batches := batchesRun(t, dir)
	refused := slices.ContainsFunc(batches, func(b batch) bool { return b.code != 0 })
	if len(batches) < 3 || !refused {
		t.Fatalf("batches = %v, want at least three, one refused for a path that changed kind", batches)
	}
	for _, b := range batches {
		if !slices.Contains(batchPaths(t, dir, b.n), "bulk/0/f0.txt") {
			continue
		}
		if b.paths != stageBatchFiles {
			t.Fatalf("the first batch staged %d paths, want %d", b.paths, stageBatchFiles)
		}
	}
	for _, b := range batches {
		if paths := batchPaths(t, dir, b.n); slices.Contains(paths, "big0.bin") && slices.Contains(paths, "big1.bin") {
			t.Fatalf("batch %d holds both 9 MiB files, over %d bytes", b.n, stageBatchBytes)
		}
	}
	for _, path := range []string{"a.log", "build/out.txt"} {
		for _, b := range batches {
			if slices.Contains(batchPaths(t, dir, b.n), path) {
				t.Fatalf("batch %d staged the ignored %s", b.n, path)
			}
		}
	}

	// The next snapshot stages nothing the refused batch held again.
	again, err := snapshotOnce(t, e, run, checkout)
	if err != nil || again != tree {
		t.Fatalf("snapshot of the unchanged checkout = %s, %v; want %s", again, err, tree)
	}
	for _, b := range batchesRun(t, dir)[len(batches):] {
		if b.code != 0 || slices.Contains(batchPaths(t, dir, b.n), "bulk/0/f0.txt") {
			t.Fatalf("the snapshot after the refused batch ran batch %v again", b)
		}
	}
}

// A batch cut short by its step ends the attempt, and the batches before
// it stay staged: the next attempt lists only what is left, and only an
// attempt that ends writes a tree.
func TestAKilledBatchKeepsTheBatchesBeforeIt(t *testing.T) {
	run := domain.RunID("run-killed")
	e, checkout := gitFilesCheckout(t, "ws-killed", run)
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	const files = 3500
	for i := range files {
		writeOld(t, filepath.Join(checkout, fmt.Sprintf("bulk/%d/f%d.txt", i%50, i)), []byte(strconv.Itoa(i)+"\n"))
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	refs := func() string {
		out, refsErr := e.git(t.Context(), store, "for-each-ref", "--format=%(refname) %(objectname)")
		if refsErr != nil {
			t.Fatal(refsErr)
		}
		return out
	}
	before := refs()
	plain := copyIndex(t, e, run)
	dir := batchWrapper(t, e)
	for _, n := range []string{"2", "4"} {
		writeGitFile(t, filepath.Join(dir, "slow."+n), "")
	}
	e.snapshotStep = 5 * time.Second

	var started []int
	for attempt := 1; attempt <= 2; attempt++ {
		if tree, attemptErr := snapshotOnce(t, e, run, checkout); attemptErr == nil || tree != "" {
			t.Fatalf("attempt %d with a batch past its step = %q, %v; want it to fail", attempt, tree, attemptErr)
		}
		started = append(started, batchesStarted(t, dir))
		if _, statErr := os.Stat(filepath.Join(store, "index")); statErr != nil {
			t.Fatalf("after failed attempt %d the staging index is gone: %v", attempt, statErr)
		}
		if strings.Contains(calls(t, dir), "write-tree") {
			t.Fatalf("failed attempt %d wrote a tree from the index it kept", attempt)
		}
		if after := refs(); after != before {
			t.Fatalf("failed attempt %d moved the store's refs:\n%s\nwant\n%s", attempt, after, before)
		}
	}
	tree, err := snapshotOnce(t, e, run, checkout)
	if err != nil {
		t.Fatal(err)
	}
	started = append(started, batchesStarted(t, dir))
	if want := []int{2, 4, 6}; !slices.Equal(started, want) {
		t.Fatalf("batches started by the end of each attempt = %v, want %v", started, want)
	}
	staged := map[string]int{}
	for n := 1; n <= 6; n++ {
		for _, path := range batchPaths(t, dir, n) {
			staged[path]++
		}
	}
	for _, n := range []int{1, 3, 5, 6} {
		for _, path := range batchPaths(t, dir, n) {
			if staged[path] != 1 && staged[path] != 2 {
				t.Fatalf("%s went to %d batches", path, staged[path])
			}
		}
	}
	for _, path := range batchPaths(t, dir, 1) {
		if staged[path] != 1 {
			t.Fatalf("%s, which the first attempt staged, was staged again", path)
		}
	}
	if total := len(batchPaths(t, dir, 3)) + len(batchPaths(t, dir, 4)); total != 2000 {
		t.Fatalf("the second attempt started with %d paths in its two batches, want 2000", total)
	}
	if last := len(batchPaths(t, dir, 5)) + len(batchPaths(t, dir, 6)); last != files-2000 {
		t.Fatalf("the third attempt staged %d paths, want the %d the first two left", last, files-2000)
	}
	if want := plainTree(t, e, checkout, plain); tree != want {
		t.Fatalf("tree after two killed attempts = %s, want %s, the tree of git add -A alone", tree, want)
	}
}

// A refusal for size still comes from the preflight, before any batch, and
// still discards the staging index.
func TestARefusalForSizeStillDiscardsTheStagingIndex(t *testing.T) {
	run := domain.RunID("run-refused")
	e, checkout := gitFilesCheckout(t, "ws-refused", run)
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	for i := range 1200 {
		writeOld(t, filepath.Join(checkout, fmt.Sprintf("small/f%d.txt", i)), []byte(strconv.Itoa(i)+"\n"))
	}
	big := make([]byte, MaxEvidenceInputBytes+1)
	if _, err := rand.Read(big); err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(checkout, "big.bin"), big)
	dir := batchWrapper(t, e)
	lock := e.snapshotLock(run)
	lock.Lock()
	_, _, err := e.stageSnapshotTreeLocked(e.steps(t.Context()), run, checkout, MaxEvidenceInputBytes, ErrEvidenceStorageLimit)
	lock.Unlock()
	if !errors.Is(err, ErrEvidenceStorageLimit) {
		t.Fatalf("staging %d bytes of new content = %v, want the evidence limit", len(big), err)
	}
	if n := batchesStarted(t, dir); n != 0 {
		t.Fatalf("%d batches ran before the refusal, want none", n)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(store, "index")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the staging index after a refusal for size: %v, want it removed", err)
	}
}

type snapshotRelay struct {
	Relay
	diffs chan events.RunDiffPayload
}

func (r *snapshotRelay) Snapshot(_ context.Context, _ domain.RunID, payload events.RunDiffPayload) error {
	select {
	case r.diffs <- payload:
	default:
	}
	return nil
}

func (r *snapshotRelay) BranchMoved(context.Context, domain.RunID, string) error { return nil }

func (r *snapshotRelay) Missing(_ context.Context, _ domain.RunID, ids []string, _ bool) ([]string, error) {
	return ids, nil
}

// In a VM the server computes the file set from the tree, so the watch
// there sends a snapshot without computing one.
func TestAVMWatchSendsNoFileStats(t *testing.T) {
	run := domain.RunID("run-vm-stats")
	e, checkout := gitFilesCheckout(t, "ws-vm-stats", run)
	relay := &snapshotRelay{diffs: make(chan events.RunDiffPayload, 8)}
	e.cfg.Relay = relay
	e.cfg.QuietPeriod = 50 * time.Millisecond
	writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	dir := batchWrapper(t, e)
	if err := e.WatchCheckout(t.Context(), "ws-vm-stats", run); err != nil {
		t.Fatal(err)
	}
	defer e.stopDiffWatch(run, false)
	select {
	case payload := <-relay.diffs:
		if payload.Tree == "" || payload.Files != nil {
			t.Fatalf("the snapshot a VM's watch sent = %+v, want a tree and no files", payload)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the watch sent no snapshot")
	}
	if strings.Contains(calls(t, dir), "--numstat") {
		t.Fatalf("a VM's watch computed file stats:\n%s", calls(t, dir))
	}
}

// FinishWatch gives up the last snapshot when its caller does, and frees
// the snapshot lock for the commit that follows.
func TestFinishWatchEndsWithItsContext(t *testing.T) {
	run := domain.RunID("run-finish")
	e, checkout := gitFilesCheckout(t, "ws-finish", run)
	e.cfg.QuietPeriod, e.cfg.MinInterval, e.cfg.MaxInterval = time.Hour, time.Hour, time.Hour
	dir := batchWrapper(t, e)
	if err := e.StartDiffWatch(t.Context(), "ws-finish", run); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	writeGitFile(t, filepath.Join(dir, "hold"), "")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		e.FinishWatch(ctx, run)
	}()
	for wait := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "adding")); err == nil {
			break
		}
		if time.Now().After(wait) {
			t.Fatal("the last snapshot did not reach git add within 30 s")
		}
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(20 * time.Second):
		t.Fatal("FinishWatch did not return within 20 s of its context ending, while git add was held for 60 s")
	}
	lock := e.snapshotLock(run)
	if !lock.TryLock() {
		t.Fatal("the snapshot lock is still held after FinishWatch returned")
	}
	lock.Unlock()
}

// storeRefs lists the refs of the run's snapshot store.
func storeRefs(t *testing.T, e *Engine, run domain.RunID) string {
	t.Helper()
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.git(t.Context(), store, "for-each-ref", "--format=%(refname) %(objectname)")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// treeHolds reports whether tree in the run's store names path.
func treeHolds(t *testing.T, e *Engine, run domain.RunID, tree, path string) bool {
	t.Helper()
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.git(t.Context(), store, "ls-tree", "-r", "--name-only", "-z", tree)
	if err != nil {
		t.Fatal(err)
	}
	return slices.Contains(strings.Split(out, "\x00"), path)
}

// An attempt whose final git add -A fails writes no tree from what its
// batches staged, and moves no ref.
func TestAFailedGitAddWritesNoTree(t *testing.T) {
	run := domain.RunID("run-add-fails")
	e, checkout := gitFilesCheckout(t, "ws-add-fails", run)
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	for i := range 1200 {
		writeOld(t, filepath.Join(checkout, fmt.Sprintf("bulk/f%d.txt", i)), []byte(strconv.Itoa(i)+"\n"))
	}
	before := storeRefs(t, e, run)
	plain := copyIndex(t, e, run)
	dir := batchWrapper(t, e)
	writeGitFile(t, filepath.Join(dir, "hold"), "")
	e.snapshotStep = 3 * time.Second
	if tree, err := snapshotOnce(t, e, run, checkout); err == nil || tree != "" {
		t.Fatalf("an attempt whose git add -A was cut short = %q, %v; want it to fail", tree, err)
	}
	if batches := batchesRun(t, dir); len(batches) < 2 {
		t.Fatalf("batches = %v, want the two of 1,200 files to have run before git add -A", batches)
	}
	if strings.Contains(calls(t, dir), "write-tree") {
		t.Fatal("an attempt whose git add -A failed wrote a tree")
	}
	if after := storeRefs(t, e, run); after != before {
		t.Fatalf("an attempt whose git add -A failed moved the store's refs:\n%s\nwant\n%s", after, before)
	}
	if err := os.Remove(filepath.Join(dir, "hold")); err != nil {
		t.Fatal(err)
	}
	tree, err := snapshotOnce(t, e, run, checkout)
	if err != nil {
		t.Fatal(err)
	}
	if want := plainTree(t, e, checkout, plain); tree != want {
		t.Fatalf("tree after the failed attempt = %s, want %s, the tree of git add -A alone", tree, want)
	}
}

// A skip-worktree entry keeps the content its index stages, as git add -A
// leaves it, when its file is listed for a batch.
func TestStagingInBatchesLeavesSkipWorktreeEntries(t *testing.T) {
	run := domain.RunID("run-skip")
	e, checkout := gitFilesCheckout(t, "ws-skip", run)
	writeOld(t, filepath.Join(checkout, "cfg.txt"), []byte("orig\n"))
	gitFileTest(t, checkout, "add", "cfg.txt")
	gitFileTest(t, checkout, "-c", "user.name=T", "-c", "user.email=t@example.test", "commit", "-q", "-m", "cfg")
	gitFileTest(t, checkout, "update-index", "--skip-worktree", "cfg.txt")
	writeOld(t, filepath.Join(checkout, "cfg.txt"), []byte("local only change\n"))
	writeOld(t, filepath.Join(checkout, "new.txt"), []byte("new\n"))
	dir := batchWrapper(t, e)
	tree, err := snapshotOnce(t, e, run, checkout)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(batchPaths(t, dir, 1), "cfg.txt") {
		t.Fatalf("the first batch staged %q, want cfg.txt among them", batchPaths(t, dir, 1))
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(checkout, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(store, "plain-index")
	if err = os.WriteFile(plain, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if want := plainTree(t, e, checkout, plain); tree != want {
		got, _ := e.git(t.Context(), store, "cat-file", "-p", tree+":cfg.txt")
		t.Fatalf("tree = %s (cfg.txt %q), want %s, the tree of git add -A alone", tree, strings.TrimSpace(got), want)
	}
}

// A file staged before an ignore rule named it, by an earlier batch of the
// same attempt or by a failed attempt, is not in the tree when git add -A
// alone would leave it out.
func TestAnIgnoreRuleUnstagesWhatAnEarlierBatchStaged(t *testing.T) {
	run := domain.RunID("run-ignore-late")
	e, checkout := gitFilesCheckout(t, "ws-ignore-late", run)
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	dir := batchWrapper(t, e)
	e.snapshotStep = 3 * time.Second

	for i := range 1200 {
		writeOld(t, filepath.Join(checkout, fmt.Sprintf("bulk/f%d.txt", i)), []byte(strconv.Itoa(i)+"\n"))
	}
	writeOld(t, filepath.Join(checkout, "drop", "a.txt"), []byte("drop\n"))
	plain := copyIndex(t, e, run)
	writeGitFile(t, filepath.Join(dir, "hold"), "")
	if _, err := snapshotOnce(t, e, run, checkout); err == nil {
		t.Fatal("an attempt whose git add -A was cut short succeeded")
	}
	if !slices.ContainsFunc(batchesRun(t, dir), func(b batch) bool { return slices.Contains(batchPaths(t, dir, b.n), "drop/a.txt") }) {
		t.Fatal("no batch of the failed attempt staged drop/a.txt")
	}
	if err := os.Remove(filepath.Join(dir, "hold")); err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(checkout, ".gitignore"), []byte("drop/\n"))
	tree, err := snapshotOnce(t, e, run, checkout)
	if err != nil {
		t.Fatal(err)
	}
	if want := plainTree(t, e, checkout, plain); tree != want || treeHolds(t, e, run, tree, "drop/a.txt") {
		t.Fatalf("tree after .gitignore named drop/ across a failed attempt = %s, want %s, the tree of git add -A alone", tree, want)
	}

	for i := range 1200 {
		writeOld(t, filepath.Join(checkout, fmt.Sprintf("more/f%d.txt", i)), []byte(strconv.Itoa(i)+"\n"))
	}
	writeOld(t, filepath.Join(checkout, "zz", "late.txt"), []byte("late\n"))
	plain = copyIndex(t, e, run)
	started := batchesStarted(t, dir)
	writeGitFile(t, filepath.Join(dir, "swap"), fmt.Sprintf("printf 'drop/\\nzz/\\n' > %s/.gitignore\n", checkout))
	if tree, err = snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	if batchesStarted(t, dir) < started+2 || !slices.Contains(batchPaths(t, dir, batchesStarted(t, dir)), "zz/late.txt") {
		t.Fatal("zz/late.txt was not staged by a batch after the first one")
	}
	if want := plainTree(t, e, checkout, plain); tree != want || treeHolds(t, e, run, tree, "zz/late.txt") {
		t.Fatalf("tree after .gitignore named zz/ between batches = %s, want %s, the tree of git add -A alone", tree, want)
	}
}

// Attempts that fail after their batches count what earlier ones staged,
// so the refusal for size comes no later than when a failure discarded
// the staging index.
func TestFailedAttemptsCountWhatTheyStaged(t *testing.T) {
	run := domain.RunID("run-grow")
	e, checkout := gitFilesCheckout(t, "ws-grow", run)
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	dir := batchWrapper(t, e)
	writeGitFile(t, filepath.Join(dir, "hold"), "")
	e.snapshotStep = 3 * time.Second
	const limit = 1 << 20
	for attempt := 1; attempt <= 4; attempt++ {
		data := make([]byte, 700<<10)
		if _, err := rand.Read(data); err != nil {
			t.Fatal(err)
		}
		writeOld(t, filepath.Join(checkout, fmt.Sprintf("grow/%d.bin", attempt)), data)
		lock := e.snapshotLock(run)
		lock.Lock()
		_, _, err := e.stageSnapshotTreeLocked(e.steps(t.Context()), run, checkout, limit, ErrEvidenceStorageLimit)
		lock.Unlock()
		if errors.Is(err, ErrEvidenceStorageLimit) {
			// With the index discarded on every failure, the second attempt
			// counted both files.
			if attempt > 2 {
				t.Fatalf("refused for size at attempt %d, want 2: %v", attempt, err)
			}
			return
		}
		if err == nil {
			t.Fatalf("attempt %d with git add -A held succeeded", attempt)
		}
	}
	t.Fatalf("no refusal for size after 4 failed attempts of 700 KiB each over a %d-byte limit", limit)
}

// The first capture of a checkout with no index of its own completes, with
// the tree git add -A alone writes.
func TestAFirstCaptureOfACheckoutWithoutAnIndexCompletes(t *testing.T) {
	run := domain.RunID("run-no-index")
	e, checkout := gitFilesCheckout(t, "ws-no-index", run)
	if err := os.Remove(filepath.Join(checkout, ".git", "index")); err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(checkout, "new.txt"), []byte("new\n"))
	tree, err := snapshotOnce(t, e, run, checkout)
	if err != nil {
		t.Fatalf("the first capture of a checkout without .git/index: %v", err)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	if want := plainTree(t, e, checkout, filepath.Join(store, "plain-index")); tree != want {
		t.Fatalf("tree = %s, want %s, the tree of git add -A alone", tree, want)
	}
}

// A new name that reads as pathspec magic, and a path a failed attempt
// staged under a directory since replaced by a symlink, give the tree git
// add -A alone writes.
func TestStagingSettlesPathsCheckIgnoreWouldRefuse(t *testing.T) {
	t.Run("pathspec magic", func(t *testing.T) {
		run := domain.RunID("run-magic")
		e, checkout := gitFilesCheckout(t, "ws-magic", run)
		if _, err := snapshotOnce(t, e, run, checkout); err != nil {
			t.Fatal(err)
		}
		writeOld(t, filepath.Join(checkout, ":(literal)x"), []byte("magic\n"))
		plain := copyIndex(t, e, run)
		tree, err := snapshotOnce(t, e, run, checkout)
		if err != nil {
			t.Fatalf("staging a top-level :(literal)x: %v", err)
		}
		if want := plainTree(t, e, checkout, plain); tree != want || !treeHolds(t, e, run, tree, ":(literal)x") {
			t.Fatalf("tree = %s, want %s, the tree of git add -A alone", tree, want)
		}
	})
	t.Run("parent became a symlink", func(t *testing.T) {
		run := domain.RunID("run-parent-link")
		e, checkout := gitFilesCheckout(t, "ws-parent-link", run)
		if _, err := snapshotOnce(t, e, run, checkout); err != nil {
			t.Fatal(err)
		}
		writeOld(t, filepath.Join(checkout, "dir", "a.txt"), []byte("a\n"))
		writeOld(t, filepath.Join(checkout, "other", "a.txt"), []byte("other\n"))
		plain := copyIndex(t, e, run)
		dir := batchWrapper(t, e)
		writeGitFile(t, filepath.Join(dir, "hold"), "")
		e.snapshotStep = 3 * time.Second
		if _, err := snapshotOnce(t, e, run, checkout); err == nil {
			t.Fatal("an attempt whose git add -A was cut short succeeded")
		}
		if !slices.ContainsFunc(batchesRun(t, dir), func(b batch) bool { return slices.Contains(batchPaths(t, dir, b.n), "dir/a.txt") }) {
			t.Fatal("no batch of the failed attempt staged dir/a.txt")
		}
		if err := os.Remove(filepath.Join(dir, "hold")); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(checkout, "dir")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("other", filepath.Join(checkout, "dir")); err != nil {
			t.Fatal(err)
		}
		tree, err := snapshotOnce(t, e, run, checkout)
		if err != nil {
			t.Fatalf("staging after dir became a symlink: %v", err)
		}
		if want := plainTree(t, e, checkout, plain); tree != want || treeHolds(t, e, run, tree, "dir/a.txt") {
			t.Fatalf("tree = %s, want %s, the tree of git add -A alone", tree, want)
		}
	})
}

// A new blob under two paths, one staged by a failed attempt and one left
// for the next, counts once against the limit.
func TestABlobStagedAcrossAFailedAttemptCountsOnce(t *testing.T) {
	run := domain.RunID("run-dup-blob")
	e, checkout := gitFilesCheckout(t, "ws-dup-blob", run)
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	const limit = 1 << 20
	data := make([]byte, 700<<10)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(checkout, "a.bin"), data)
	dir := batchWrapper(t, e)
	writeGitFile(t, filepath.Join(dir, "hold"), "")
	e.snapshotStep = 3 * time.Second
	stage := func() error {
		lock := e.snapshotLock(run)
		lock.Lock()
		defer lock.Unlock()
		_, _, err := e.stageSnapshotTreeLocked(e.steps(t.Context()), run, checkout, limit, ErrEvidenceStorageLimit)
		return err
	}
	if err := stage(); err == nil || errors.Is(err, ErrEvidenceStorageLimit) {
		t.Fatalf("the attempt with git add -A held = %v, want it cut short", err)
	}
	if err := os.Remove(filepath.Join(dir, "hold")); err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(checkout, "b.bin"), data)
	if err := stage(); err != nil {
		t.Fatalf("staging %d new bytes under two paths over a %d-byte limit: %v", len(data), limit, err)
	}
}

// expiringContext reports its deadline passed once the file expire exists.
// Its Done never closes, so no git it started is killed.
type expiringContext struct {
	context.Context
	expire string
}

func (c expiringContext) Err() error {
	if _, err := os.Stat(c.expire); err == nil {
		return context.DeadlineExceeded
	}
	return c.Context.Err()
}

// The first capture of a checkout with no index of its own completes
// beside the staging index's lock a killed git left in the store.
func TestAStaleIndexLockDoesNotStopAFirstCapture(t *testing.T) {
	run := domain.RunID("run-stale-index-lock")
	e, checkout := gitFilesCheckout(t, "ws-stale-index-lock", run)
	if err := os.Remove(filepath.Join(checkout, ".git", "index")); err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(checkout, "new.txt"), []byte("new\n"))
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(store, 0o700); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, filepath.Join(store, "index.lock"), "")
	if _, err = snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatalf("a first capture beside a stale index lock: %v", err)
	}
}

// Taking out what an ignore rule leaves out ends with its step.
func TestDropIgnoredEndsWithItsStep(t *testing.T) {
	run := domain.RunID("run-drop-ignored-step")
	e, checkout := gitFilesCheckout(t, "ws-drop-ignored-step", run)
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	index, base, err := e.keptIndex(t.Context(), store, checkout, run)
	if err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(checkout, "new.txt"), []byte("new\n"))
	if err = e.stageBatches(sameContext(t.Context()), checkout, index, []treeEntry{{path: "new.txt", size: 4}}); err != nil {
		t.Fatal(err)
	}
	expire := filepath.Join(t.TempDir(), "expire")
	writeGitFile(t, expire, "")
	if err = e.dropIgnored(expiringContext{Context: t.Context(), expire: expire}, checkout, store, base, index); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("dropIgnored past its step's end returned %v, want the deadline", err)
	}
}

// headRelay reports each HEAD the watch sends, and holds a snapshot with a
// tree until its context ends while hold is set.
type headRelay struct {
	snapshotRelay
	hold  bool
	heads chan string
}

func (r *headRelay) Snapshot(ctx context.Context, run domain.RunID, payload events.RunDiffPayload) error {
	if r.hold && payload.Tree != "" {
		<-ctx.Done()
		return ctx.Err()
	}
	return r.snapshotRelay.Snapshot(ctx, run, payload)
}

func (r *headRelay) BranchMoved(_ context.Context, _ domain.RunID, head string) error {
	r.heads <- head
	return nil
}

// A polling watch, which sees no HEAD event, reports a new HEAD under its
// own deadline while the snapshot fails or waits for the server.
func TestAPollingWatchReportsHeadBesideASlowSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name string
		hold bool
	}{{"base-cut", false}, {"unacknowledged", true}} {
		t.Run(tc.name, func(t *testing.T) {
			run := domain.RunID("run-head-" + tc.name)
			e, checkout := gitFilesCheckout(t, domain.WorkspaceID("ws-head-"+tc.name), run)
			relay := &headRelay{snapshotRelay: snapshotRelay{diffs: make(chan events.RunDiffPayload, 8)}, hold: tc.hold, heads: make(chan string, 8)}
			e.cfg.Relay = relay
			gitFileTest(t, checkout, "update-ref", "refs/remotes/origin/main", "HEAD")
			meta, err := e.readRunMeta(run)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.hold {
				dir := t.TempDir()
				useGitWrapper(t, e, filepath.Join(dir, "git"), `case " $* " in *" merge-base "*) exec /bin/sleep 60 ;; esac`)
			}
			e.vmSnapshot = 2 * time.Second
			writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")
			gitFileTest(t, checkout, "add", "new.txt")
			gitFileTest(t, checkout, "-c", "user.name=T", "-c", "user.email=t@example.test", "commit", "-q", "-m", "new")
			head := gitOutput(t, checkout, "rev-parse", "HEAD")
			ctx, cancel := context.WithCancel(t.Context())
			w := &diffWatch{e: e, run: run, checkout: checkout, base: meta.Base, baseBranch: "main", ctx: ctx, cancel: cancel, polling: true}
			done := make(chan struct{})
			go func() {
				defer close(done)
				w.snapshot()
			}()
			defer func() {
				cancel()
				<-done
			}()
			select {
			case got := <-relay.heads:
				if got != head {
					t.Fatalf("the watch reported HEAD %s, want %s", got, head)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("the watch reported no HEAD within 20 s")
			}
		})
	}
}

// A VM's snapshot that runs out of its total keeps the batches it staged,
// and the next attempt continues from them, so a change set no single
// attempt can stage is recorded after several.
func TestAVMSnapshotThatNeedsSeveralAttemptsCompletes(t *testing.T) {
	run := domain.RunID("run-vm-attempts")
	e, checkout := gitFilesCheckout(t, "ws-vm-attempts", run)
	relay := &snapshotRelay{diffs: make(chan events.RunDiffPayload, 64)}
	e.cfg.Relay = relay
	e.cfg.QuietPeriod, e.cfg.MinInterval = 50*time.Millisecond, 50*time.Millisecond
	const files = 6 * stageBatchFiles
	for i := range files {
		writeOld(t, filepath.Join(checkout, fmt.Sprintf("bulk/%d/f%d.txt", i%60, i)), []byte(strconv.Itoa(i)+"\n"))
	}
	dir := batchWrapper(t, e)
	// Each batch takes at least a second, so one 4-second attempt stages
	// at most four of the six.
	writeGitFile(t, filepath.Join(dir, "pace"), "1")
	e.snapshotStep, e.vmSnapshot = 3*time.Second, 4*time.Second
	if err := e.WatchCheckout(t.Context(), "ws-vm-attempts", run); err != nil {
		t.Fatal(err)
	}
	defer e.stopDiffWatch(run, false)
	failed := 0
	deadline := time.After(2 * time.Minute)
	for {
		select {
		case payload := <-relay.diffs:
			if payload.Tree == "" {
				failed++
				continue
			}
			store, err := e.snapshotStorePath(run)
			if err != nil {
				t.Fatal(err)
			}
			out, err := e.git(t.Context(), store, "ls-tree", "-r", "--name-only", payload.Tree, "bulk")
			if err != nil {
				t.Fatal(err)
			}
			if n := len(strings.Fields(out)); n != files {
				t.Fatalf("the recorded tree holds %d of the %d files", n, files)
			}
			if failed == 0 {
				t.Fatal("the first attempt recorded the tree; want it to run out of its total")
			}
			return
		case <-deadline:
			t.Fatalf("no tree recorded after %d failed attempts and %d staging batches", failed, batchesStarted(t, dir))
		}
	}
}

// Comparing the staging index with its base reads both listings as git
// writes them, so its memory does not grow with the index.
func TestIndexChangesReadsTheListingsAsGitWritesThem(t *testing.T) {
	run := domain.RunID("run-index-stream")
	e, checkout := gitFilesCheckout(t, "ws-index-stream", run)
	// The change sorts first: a listing's last entry is known to be one
	// path's last only at its end.
	writeOld(t, filepath.Join(checkout, "zz.txt"), []byte("zz\n"))
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	index, base, err := e.keptIndex(t.Context(), store, checkout, run)
	if err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(checkout, "0new.txt"), []byte("new\n"))
	if err = e.stageBatches(sameContext(t.Context()), checkout, index, []treeEntry{{path: "0new.txt", size: 4}}); err != nil {
		t.Fatal(err)
	}
	dir := batchWrapper(t, e)
	writeGitFile(t, filepath.Join(dir, "stream"), "")
	var changed []string
	err = e.indexChanges(t.Context(), store, base, index, func(path string, _, _ *stagedEntry) error {
		changed = append(changed, path)
		writeGitFile(t, filepath.Join(dir, "go"), "")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(changed, []string{"0new.txt"}) {
		t.Fatalf("changed paths = %q, want 0new.txt", changed)
	}
	if _, err = os.Stat(filepath.Join(dir, "late")); err == nil {
		t.Fatal("the change was seen only after git ended its listing")
	}
}

// A tracked file an ignore rule names, whose removal a cut-short attempt
// staged and which is back before the next attempt, stays in the tree, as
// git add -A alone keeps it.
func TestARestoredIgnoredFileStaysTracked(t *testing.T) {
	run := domain.RunID("run-restored-ignored")
	e, checkout := gitFilesCheckout(t, "ws-restored-ignored", run)
	writeOld(t, filepath.Join(checkout, "keep.log"), []byte("kept\n"))
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(checkout, ".gitignore"), []byte("*.log\n"))
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	plain := copyIndex(t, e, run)
	if err := os.Remove(filepath.Join(checkout, "keep.log")); err != nil {
		t.Fatal(err)
	}
	dir := batchWrapper(t, e)
	writeGitFile(t, filepath.Join(dir, "holdtree"), "")
	e.snapshotStep = 3 * time.Second
	if _, err := snapshotOnce(t, e, run, checkout); err == nil {
		t.Fatal("an attempt whose git write-tree was cut short succeeded")
	}
	if !strings.Contains(calls(t, dir), "add -A") {
		t.Fatal("the cut-short attempt never ran git add -A")
	}
	if err := os.Remove(filepath.Join(dir, "holdtree")); err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(checkout, "keep.log"), []byte("kept\n"))
	tree, err := snapshotOnce(t, e, run, checkout)
	if err != nil {
		t.Fatal(err)
	}
	if want := plainTree(t, e, checkout, plain); tree != want || !treeHolds(t, e, run, tree, "keep.log") {
		t.Fatalf("tree after keep.log came back = %s, want %s, the tree of git add -A alone", tree, want)
	}
}

// A file a cut-short attempt staged counts as it is now: once when it was
// replaced, and not at all when it was removed.
func TestAFileACutShortAttemptStagedCountsAsItIsNow(t *testing.T) {
	for _, tc := range []struct {
		name, path string
	}{{"replaced", "a.bin"}, {"removed", "b.bin"}} {
		t.Run(tc.name, func(t *testing.T) {
			run := domain.RunID("run-staged-" + tc.name)
			e, checkout := gitFilesCheckout(t, domain.WorkspaceID("ws-staged-"+tc.name), run)
			if _, err := snapshotOnce(t, e, run, checkout); err != nil {
				t.Fatal(err)
			}
			const limit = 1 << 20
			random := func() []byte {
				data := make([]byte, 700<<10)
				if _, err := rand.Read(data); err != nil {
					t.Fatal(err)
				}
				return data
			}
			writeOld(t, filepath.Join(checkout, "a.bin"), random())
			dir := batchWrapper(t, e)
			writeGitFile(t, filepath.Join(dir, "hold"), "")
			e.snapshotStep = 3 * time.Second
			stage := func() error {
				lock := e.snapshotLock(run)
				lock.Lock()
				defer lock.Unlock()
				_, _, err := e.stageSnapshotTreeLocked(e.steps(t.Context()), run, checkout, limit, ErrEvidenceStorageLimit)
				return err
			}
			if err := stage(); err == nil || errors.Is(err, ErrEvidenceStorageLimit) {
				t.Fatalf("the attempt with git add -A held = %v, want it cut short", err)
			}
			if err := os.Remove(filepath.Join(dir, "hold")); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(checkout, "a.bin")); err != nil {
				t.Fatal(err)
			}
			writeOld(t, filepath.Join(checkout, tc.path), random())
			if err := stage(); err != nil {
				t.Fatalf("staging 700 KiB in place of what a cut-short attempt staged, over a %d-byte limit: %v", limit, err)
			}
		})
	}
}

// A path a cut-short attempt staged where a linked worktree now stands is
// not in the tree, as git add -A alone leaves a linked worktree out.
func TestAPathUnderANewLinkedWorktreeIsNotKept(t *testing.T) {
	run := domain.RunID("run-worktree-late")
	e, checkout := gitFilesCheckout(t, "ws-worktree-late", run)
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(checkout, "dir", "x.txt"), []byte("x\n"))
	plain := copyIndex(t, e, run)
	dir := batchWrapper(t, e)
	writeGitFile(t, filepath.Join(dir, "hold"), "")
	e.snapshotStep = 3 * time.Second
	if _, err := snapshotOnce(t, e, run, checkout); err == nil {
		t.Fatal("an attempt whose git add -A was cut short succeeded")
	}
	if !slices.ContainsFunc(batchesRun(t, dir), func(b batch) bool { return slices.Contains(batchPaths(t, dir, b.n), "dir/x.txt") }) {
		t.Fatal("no batch of the failed attempt staged dir/x.txt")
	}
	if err := os.Remove(filepath.Join(dir, "hold")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(checkout, "dir")); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, checkout, "worktree", "add", "-q", "--detach", filepath.Join(checkout, "dir"))
	tree, err := snapshotOnce(t, e, run, checkout)
	if err != nil {
		t.Fatal(err)
	}
	if want := plainTree(t, e, checkout, plain); tree != want || treeHolds(t, e, run, tree, "dir/x.txt") {
		t.Fatalf("tree after dir became a linked worktree = %s, want %s, the tree of git add -A alone", tree, want)
	}
}

// orderBus records the type of each payload published.
type orderBus struct {
	events.Bus
	mu    sync.Mutex
	kinds []string
}

func (b *orderBus) Publish(_ context.Context, ev events.Event) (events.Event, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.kinds = append(b.kinds, fmt.Sprintf("%T", ev.Payload))
	return ev, nil
}

// On the server's disk a polling watch publishes its run.diff before a
// moved HEAD, so a slow branch publish does not hold the diff back.
func TestAPollingWatchOnTheServersDiskPublishesTheDiffFirst(t *testing.T) {
	run := domain.RunID("run-disk-order")
	e, checkout := gitFilesCheckout(t, "ws-disk-order", run)
	bus := &orderBus{}
	e.cfg.Bus = bus
	meta, err := e.readRunMeta(run)
	if err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	gitFileTest(t, checkout, "add", "new.txt")
	gitFileTest(t, checkout, "-c", "user.name=T", "-c", "user.email=t@example.test", "commit", "-q", "-m", "new")
	writeGitFile(t, filepath.Join(checkout, "more.txt"), "more\n")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &diffWatch{e: e, run: run, checkout: checkout, base: meta.Base, baseBranch: "main", ctx: ctx, cancel: cancel, polling: true}
	w.snapshot()
	bus.mu.Lock()
	kinds := slices.Clone(bus.kinds)
	bus.mu.Unlock()
	diff := slices.Index(kinds, "events.RunDiffPayload")
	branch := slices.Index(kinds, "events.GitBranchPayload")
	if diff < 0 || branch < 0 || branch < diff {
		t.Fatalf("published %q, want the run.diff before the moved branch", kinds)
	}
}
