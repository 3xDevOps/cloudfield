package gitengine

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// heldRepoWithBlob is an engine whose workspace ws holds one blob, only
// under refs/heads/research, and a diff history for run.
func heldRepoWithBlob(t *testing.T) (e *Engine, repo, blob string, run domain.RunID) {
	t.Helper()
	e = newUnitEngine(t)
	repo = filepath.Join(e.cfg.ReposDir, "ws.git")
	gitOutput(t, t.TempDir(), "init", "-q", "--bare", repo)
	work := t.TempDir()
	gitOutput(t, work, "init", "-q")
	if err := os.WriteFile(filepath.Join(work, "research.bin"), []byte("held only under a ref that goes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, work, "add", "research.bin")
	gitOutput(t, work, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "research")
	gitOutput(t, work, "push", "-q", repo, "HEAD:refs/heads/research")
	blob = gitOutput(t, work, "rev-parse", "HEAD:research.bin")
	run = "ses1"
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(store, 0o700); err != nil {
		t.Fatal(err)
	}
	return e, repo, blob, run
}

func pinCommits(t *testing.T, repo string, run domain.RunID) string {
	t.Helper()
	return gitOutput(t, repo, "rev-list", "--count", heldPinRoot+string(run))
}

func TestPinnedHeldWaitsForARunningPrune(t *testing.T) {
	e, repo, blob, run := heldRepoWithBlob(t)
	answer := e.pinnedHeld(run, runMeta{Workspace: "ws"}, repo)
	release, err := e.fenceRepo(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		missing []string
		err     error
	}
	done := make(chan result, 1)
	go func() {
		missing, err := answer(context.Background(), []string{blob})
		done <- result{missing, err}
	}()
	select {
	case r := <-done:
		release()
		t.Fatalf("the held answer came while a prune ran: %v, %v", r.missing, r.err)
	case <-time.After(300 * time.Millisecond):
	}
	// What the evidence prune does under the lock.
	gitOutput(t, repo, "update-ref", "-d", "refs/heads/research")
	gitOutput(t, repo, "reflog", "expire", "--expire=now", "--all")
	gitOutput(t, repo, "gc", "--prune=now", "--quiet")
	release()
	r := <-done
	if r.err != nil || !slices.Equal(r.missing, []string{blob}) {
		t.Fatalf("held answer after the prune = %v, %v; want the pruned blob as lacked", r.missing, r.err)
	}
}

func TestPinnedHeldPinsEachBlobOnce(t *testing.T) {
	e, repo, blob, run := heldRepoWithBlob(t)
	ctx := context.Background()
	for range 3 {
		if missing, err := e.pinnedHeld(run, runMeta{Workspace: "ws"}, repo)(ctx, []string{blob}); err != nil || len(missing) != 0 {
			t.Fatalf("held answer = %v, %v", missing, err)
		}
	}
	if n := pinCommits(t, repo, run); n != "1" {
		t.Fatalf("three answers about one held blob made %s pin commits, want 1", n)
	}
	// A restarted server reads what the pin keeps.
	restarted, err := New(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	if _, err = restarted.pinnedHeld(run, runMeta{Workspace: "ws"}, repo)(ctx, []string{blob}); err != nil {
		t.Fatal(err)
	}
	if n := pinCommits(t, repo, run); n != "1" {
		t.Fatalf("a restarted server pinned the same blob again: %s pin commits", n)
	}
}

func TestPinnedHeldRefusesAfterTheHistoryWent(t *testing.T) {
	e, repo, blob, run := heldRepoWithBlob(t)
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(store); err != nil {
		t.Fatal(err)
	}
	_, err = e.pinnedHeld(run, runMeta{Workspace: "ws"}, repo)(context.Background(), []string{blob})
	if err == nil || !strings.Contains(err.Error(), "was removed") {
		t.Fatalf("held answer after the history went = %v, want a refusal", err)
	}
	if refs := gitOutput(t, repo, "for-each-ref", heldPinRoot); refs != "" {
		t.Fatalf("a receive that outlived the history pinned %s", refs)
	}
}

func TestEachHeldCountHasItsOwnBudget(t *testing.T) {
	e, _, blob, run := heldRepoWithBlob(t)
	w := &vmWatch{e: e, run: run, meta: runMeta{Workspace: "ws"}, ctx: context.Background(), heldIDs: vmWatchBurst * maxHeldIDs, heldAt: time.Now()}
	over := make([]string, maxHeldIDs+1)
	for i := range over {
		over[i] = blob
	}
	if _, err := w.answerHeld(over, true); err == nil {
		t.Fatal("a count past the budget was answered")
	}
	if _, err := w.answerHeld([]string{blob}, false); err == nil {
		t.Fatal("the same count was answered past its budget")
	}
	if _, err := w.answerHeld([]string{blob}, true); err != nil {
		t.Fatalf("the next count = %v, want a budget of its own", err)
	}
}

func TestOnlyBytesKeepAReceiveAlive(t *testing.T) {
	resets := 0
	w := &idleResetWriter{w: io.Discard, reset: func() { resets++ }}
	for range 3 {
		if _, err := w.Write(nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.Write([]byte("PACK")); err != nil {
		t.Fatal(err)
	}
	if resets != 1 {
		t.Fatalf("three empty writes and one of bytes reset the idle timer %d times, want 1", resets)
	}
	var steps []string
	w = &idleResetWriter{w: io.Discard, reset: func() { steps = append(steps, "reset") }, stop: func() { steps = append(steps, "stop") }}
	_, _ = w.answering(func(context.Context, []string) ([]string, error) {
		steps = append(steps, "answer")
		return nil, nil
	})(context.Background(), []string{"a"})
	if !slices.Equal(steps, []string{"stop", "answer", "reset"}) {
		t.Fatalf("the idle timer around a held answer = %v, want it stopped while the server answers", steps)
	}
}

func TestPinHeldTreesWaitsForARunningPrune(t *testing.T) {
	e, repo, _, run := heldRepoWithBlob(t)
	tree := gitOutput(t, repo, "rev-parse", "refs/heads/research^{tree}")
	release, err := e.fenceRepo(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.pinBorrowed(context.Background(), repo, run, []string{tree}, nil) }()
	select {
	case err := <-done:
		release()
		t.Fatalf("the tree pin ran while a prune did: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	gitOutput(t, repo, "update-ref", "-d", "refs/heads/research")
	gitOutput(t, repo, "reflog", "expire", "--expire=now", "--all")
	gitOutput(t, repo, "gc", "--prune=now", "--quiet")
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if refs := gitOutput(t, repo, "for-each-ref", heldPinRoot); refs != "" {
		t.Fatalf("a tree the prune removed was pinned: %s", refs)
	}
}

func TestAPruneDelaysOnlyItsOwnWorkspace(t *testing.T) {
	e, repo, blob, run := heldRepoWithBlob(t)
	other := filepath.Join(e.cfg.ReposDir, "ws2.git")
	gitOutput(t, t.TempDir(), "init", "-q", "--bare", other)
	ctx := context.Background()
	release, err := e.fenceRepo(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	// The evidence prune of ws2 holds this too.
	e.repoMaintenanceMu.Lock()
	defer e.repoMaintenanceMu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, heldErr := e.pinnedHeld(run, runMeta{Workspace: "ws"}, repo)(ctx, []string{blob})
		done <- heldErr
	}()
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a prune of another workspace delayed this one's held answer")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	go func() {
		_, heldErr := e.pinnedHeld(run, runMeta{Workspace: "ws2"}, other)(cancelled, []string{blob})
		done <- heldErr
	}()
	select {
	case err = <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("a held answer waiting on a prune after its caller left = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a held answer kept waiting on a prune after its caller left")
	}
}

func TestRemovalsOfHeldContentWaitForTheFence(t *testing.T) {
	e, repo, _, run := heldRepoWithBlob(t)
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(store, "objects", "info"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(store, "objects", "info", "alternates"), []byte(filepath.Join(repo, "objects")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	release, err := e.fenceRepo(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for name, remove := range map[string]func(context.Context) error{
		"the evidence prune":  func(ctx context.Context) error { return e.pruneEvidence(ctx, "ws") },
		"the history removal": func(ctx context.Context) error { return e.removeRunHistory(ctx, run) },
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		err = remove(ctx)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%s while a pin held the fence = %v, want it to wait", name, err)
		}
	}
	if _, err = os.Stat(store); err != nil {
		t.Fatalf("the history went while a pin held the fence: %v", err)
	}
}

func TestARestartSeedsOnlyWhatThePinNames(t *testing.T) {
	e, repo, blob, run := heldRepoWithBlob(t)
	ctx := context.Background()
	tree := gitOutput(t, repo, "rev-parse", "refs/heads/research^{tree}")
	if err := e.pinBorrowed(ctx, repo, run, []string{tree}, nil); err != nil {
		t.Fatal(err)
	}
	kept, err := e.pinnedObjects(ctx, repo, heldPinRoot+string(run))
	if err != nil {
		t.Fatal(err)
	}
	if !kept[tree] || kept[blob] {
		t.Fatalf("seed has the pinned tree %v and a blob inside it %v; want only the tree", kept[tree], kept[blob])
	}
	if _, err = e.pinnedObjects(ctx, filepath.Join(t.TempDir(), "gone.git"), heldPinRoot+string(run)); err == nil {
		t.Fatal("a pin that could not be read seeded an empty set")
	}
}

func TestARefusalKeepsTheHistoryOfAnAcceptedTree(t *testing.T) {
	e := newUnitEngine(t)
	ctx := context.Background()
	store, err := e.snapshotStorePath("ses1")
	if err != nil {
		t.Fatal(err)
	}
	gitOutput(t, t.TempDir(), "init", "-q", "--bare", store)
	tree := func(content string) string {
		cmd := exec.Command("git", "-C", store, "hash-object", "-w", "--stdin")
		cmd.Stdin = strings.NewReader(content)
		out, outErr := cmd.Output()
		if outErr != nil {
			t.Fatal(outErr)
		}
		mk := exec.Command("git", "-C", store, "mktree")
		mk.Stdin = strings.NewReader("100644 blob " + strings.TrimSpace(string(out)) + "\tnotes.txt\n")
		id, mkErr := mk.Output()
		if mkErr != nil {
			t.Fatal(mkErr)
		}
		return strings.TrimSpace(string(id))
	}
	a, b, c, d, f := tree("A\n"), tree("B\n"), tree("C\n"), tree("D\n"), tree("F\n")
	gitOutput(t, store, "update-ref", "refs/aether/base", a)
	record := func(staged string, publishErr error) error {
		_, recordErr := e.recordWatchSnapshot(ctx, "ses1", "", func() (string, bool, error) {
			fresh, retainErr := e.retainSnapshot(ctx, store, staged)
			return staged, fresh, retainErr
		}, func(string) error { return publishErr })
		return recordErr
	}
	for _, accepted := range []string{a, b} {
		if err = record(accepted, nil); err != nil {
			t.Fatal(err)
		}
	}
	// The session goes back to A, and the server refuses it this time, for
	// too little free disk say.
	if err = record(a, ErrSnapshotStorageLimit); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("refused snapshot = %v", err)
	}
	if ok, _ := e.refExists(ctx, store, snapshotHistoryRoot+a); !ok {
		t.Fatal("a refusal deleted the history of a tree the server accepted before")
	}
	if err = record(c, ErrSnapshotStorageLimit); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("refused snapshot = %v", err)
	}
	if ok, _ := e.refExists(ctx, store, snapshotHistoryRoot+c); ok {
		t.Fatal("a tree only the refused attempt staged kept its history ref")
	}
	// The watch drops before the server answers for D, so the interval stays
	// inflight; the replay resumes D without staging it and is refused.
	if err = record(d, errors.New("stream broken")); err == nil {
		t.Fatal("a failed publish recorded the snapshot")
	}
	if err = record(a, ErrSnapshotStorageLimit); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("refused replay = %v", err)
	}
	if ok, _ := e.refExists(ctx, store, snapshotHistoryRoot+d); ok {
		t.Fatal("a tree refused on its replay kept the history ref its staging gave it")
	}
	if ok, _ := e.refExists(ctx, store, snapshotInflightFreshRef); ok {
		t.Fatal("a refusal left the refused tree pinned as the fresh inflight tree")
	}
	for _, accepted := range []string{a, b} {
		if ok, _ := e.refExists(ctx, store, snapshotHistoryRoot+accepted); !ok {
			t.Fatal("a refused replay deleted the history of a tree the server accepted before")
		}
	}
	// F is accepted on its replay, comes back, and is refused on a replay.
	for _, publishErr := range []error{errors.New("stream broken"), nil, errors.New("stream broken"), ErrSnapshotStorageLimit} {
		if err = record(f, publishErr); !errors.Is(err, publishErr) {
			t.Fatalf("record F = %v, want %v", err, publishErr)
		}
	}
	if ok, _ := e.refExists(ctx, store, snapshotHistoryRoot+f); !ok {
		t.Fatal("a refused replay deleted the history of a tree the server accepted on an earlier replay")
	}
}

func TestAGuestThatStartsEveryQuestionKeepsTheWatchRate(t *testing.T) {
	e, _, blob, run := heldRepoWithBlob(t)
	// The watch can answer two more ids, and refills next to none while the
	// test runs.
	e.cfg.MinInterval = 1000 * time.Hour
	w := &vmWatch{e: e, run: run, meta: runMeta{Workspace: "ws"}, ctx: context.Background(), heldIDs: 2, heldAt: time.Now()}
	for range 2 {
		if _, err := w.answerHeld([]string{blob}, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.answerHeld([]string{blob}, true); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("a third question marked as a new count = %v, want the watch's rate to refuse it", err)
	}
}

type startsRelay struct {
	Relay
	starts []bool
}

func (r *startsRelay) Missing(_ context.Context, _ domain.RunID, ids []string, start bool) ([]string, error) {
	r.starts = append(r.starts, start)
	return ids, nil
}

func TestACountStartsOnceOverItsHashBatches(t *testing.T) {
	e := newUnitEngine(t)
	relay := &startsRelay{}
	e.cfg.Relay = relay
	ctx := context.Background()
	count := heldContent{relay: "ses1", asked: new(bool)}
	for range 3 {
		if _, err := e.lacked(ctx, count, []string{"a"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.lacked(ctx, heldContent{relay: "ses1", asked: new(bool)}, []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if want := []bool{true, false, false, true}; !slices.Equal(relay.starts, want) {
		t.Fatalf("starts of two counts, the first over three batches = %v, want %v", relay.starts, want)
	}
}

func TestRemovingAVMCheckoutForgetsItsPinCache(t *testing.T) {
	e, repo, blob, run := heldRepoWithBlob(t)
	ctx := context.Background()
	if _, err := e.pinnedHeld(run, runMeta{Workspace: "ws"}, repo)(ctx, []string{blob}); err != nil {
		t.Fatal(err)
	}
	checkout, err := e.checkoutPath(run)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := e.runMetaPath(run)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.removeVMCheckout(ctx, run, checkout, meta); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if kept := e.heldPins[run]; kept != nil {
		t.Fatalf("the pin cache of a removed VM checkout kept %d objects", len(kept))
	}
}
