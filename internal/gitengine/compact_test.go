package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// writeLooseCommit writes, as loose objects, a commit whose tree holds n
// blobs, and points ref at it.
func writeLooseCommit(t *testing.T, e *Engine, repo, ref, tag string, n int) string {
	t.Helper()
	ctx := t.Context()
	var stream bytes.Buffer
	stream.WriteString("commit refs/heads/main\ncommitter Compact Test <compact@example.test> 0 +0000\ndata 6\nloose\n")
	for i := range n {
		data := fmt.Sprintf("%s blob %d\n", tag, i)
		fmt.Fprintf(&stream, "M 100644 inline f%06d\ndata %d\n%s\n", i, len(data), data)
	}
	scratch := t.TempDir()
	if _, err := e.git(ctx, "", "init", "--bare", "-q", scratch); err != nil {
		t.Fatal(err)
	}
	if _, err := e.gitInput(ctx, scratch, e.gitEnv(), stream.Bytes(), "fast-import", "--quiet"); err != nil {
		t.Fatal(err)
	}
	commit, err := e.git(ctx, scratch, "rev-parse", "refs/heads/main")
	if err != nil {
		t.Fatal(err)
	}
	packs, err := filepath.Glob(filepath.Join(scratch, "objects", "pack", "*.pack"))
	if err != nil || len(packs) != 1 {
		t.Fatalf("fast-import packs = %v, %v", packs, err)
	}
	pack, err := os.ReadFile(packs[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.gitInput(ctx, repo, e.gitEnv(), pack, "unpack-objects", "-q"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.git(ctx, repo, "update-ref", ref, commit); err != nil {
		t.Fatal(err)
	}
	return commit
}

func looseObjects(t *testing.T, e *Engine, repo string) int {
	t.Helper()
	out, err := e.git(t.Context(), repo, "count-objects", "-v")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(out, "\n") {
		if count, ok := strings.CutPrefix(line, "count: "); ok {
			n, convErr := strconv.Atoi(count)
			if convErr != nil {
				t.Fatal(convErr)
			}
			return n
		}
	}
	t.Fatalf("count-objects printed no count: %s", out)
	return 0
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func TestWritesCompactAnIdleWorkspaceRepository(t *testing.T) {
	e := newUnitEngine(t)
	e.mu.Lock()
	e.compactions.delay = 20 * time.Millisecond
	e.mu.Unlock()
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	pinned := writeLooseCommit(t, e, repo, historyPinRoot+"run-old", "pinned", compactLoose/2)
	held := writeLooseCommit(t, e, repo, "refs/aether/held/run-held", "held", compactLoose/2)
	young, err := e.gitInput(ctx, repo, e.gitEnv(), []byte("young and unreachable\n"), "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	old, err := e.gitInput(ctx, repo, e.gitEnv(), []byte("old and unreachable\n"), "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	weeksAgo := time.Now().Add(-21 * 24 * time.Hour)
	if err = os.Chtimes(filepath.Join(repo, "objects", old[:2], old[2:]), weeksAgo, weeksAgo); err != nil {
		t.Fatal(err)
	}
	before := looseObjects(t, e, repo)

	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "compact", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(checkout, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitFileTest(t, checkout, "config", "user.name", "Compact Test")
	gitFileTest(t, checkout, "config", "user.email", "compact@example.test")
	gitFileTest(t, checkout, "add", "-A")
	gitFileTest(t, checkout, "commit", "-q", "-m", "work")
	if _, err = e.PublishRunBranch(ctx, "run1"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the compaction to pack the loose objects", func() bool { return looseObjects(t, e, repo) == 0 })
	// The compaction holds the lock until it is done.
	done := e.repoLock("ws1")
	done.RLock()
	defer done.RUnlock()
	t.Logf("loose objects before the publish %d, after the compaction %d", before, looseObjects(t, e, repo))
	for _, ref := range []string{historyPinRoot + "run-old", "refs/aether/held/run-held"} {
		if _, revErr := e.git(ctx, repo, "rev-list", "--objects", ref); revErr != nil {
			t.Errorf("objects %s reaches after the compaction: %v", ref, revErr)
		}
	}
	// A fetch can find an old unreachable commit present and point a ref at
	// it without copying it, so the compaction deletes nothing.
	for name, id := range map[string]string{"pinned commit": pinned, "held commit": held, "young unreachable blob": young, "unreachable blob three weeks old": old} {
		if _, catErr := e.git(ctx, repo, "cat-file", "-e", id); catErr != nil {
			t.Errorf("%s %s is gone after the compaction: %v", name, id, catErr)
		}
	}
}

// A workspace is idle when no session uses it (Config.WorkspaceIdle), no
// session checkout of it is watched and nothing was written into it for
// the compaction's delay.
func TestCompactionWaitsForAnIdleWorkspace(t *testing.T) {
	var sessions atomic.Bool
	dir := t.TempDir()
	e, err := New(Config{
		ReposDir: filepath.Join(dir, "repos"), CheckoutsDir: filepath.Join(dir, "checkouts"),
		WorkspaceIdle: func(context.Context, domain.WorkspaceID) (bool, error) { return !sessions.Load(), nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	writeLooseCommit(t, e, repo, "refs/heads/loose", "loose", compactLoose+100)
	before := looseObjects(t, e, repo)
	notYet := func(why string) {
		t.Helper()
		if compactErr := e.compactRepo(ctx, "ws1"); !errors.Is(compactErr, errCompactLater) {
			t.Fatalf("compaction %s: %v, want errCompactLater", why, compactErr)
		}
		if n := looseObjects(t, e, repo); n != before {
			t.Fatalf("compaction %s packed loose objects: %d, then %d", why, before, n)
		}
	}

	sessions.Store(true)
	notYet("while a session uses the workspace")
	sessions.Store(false)

	e.mu.Lock()
	e.compactions.delay = time.Hour
	e.mu.Unlock()
	e.compactAfterWrite("ws1")
	notYet("within the delay after a write")
	e.mu.Lock()
	e.compactions.delay = 0
	e.mu.Unlock()

	if _, _, err = e.CreateRunCheckout(ctx, "ws1", "run1", "main", "watched", ""); err != nil {
		t.Fatal(err)
	}
	if err = e.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	notYet("while a session checkout is watched")
	e.StopDiffWatch("run1")

	if err = e.compactRepo(ctx, "ws1"); err != nil {
		t.Fatal(err)
	}
	if n := looseObjects(t, e, repo); n != 0 {
		t.Fatalf("loose objects after an idle compaction: %d, want 0", n)
	}
}

func TestCompactionPacksReachableAndUnreachableLooseObjects(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	unreachable := writeLooseCommit(t, e, repo, "refs/heads/gone", "gone", compactLoose)
	if _, err = e.git(ctx, repo, "update-ref", "-d", "refs/heads/gone"); err != nil {
		t.Fatal(err)
	}
	writeLooseCommit(t, e, repo, "refs/aether/held/run-held", "held", 200)
	if err = e.compactRepo(ctx, "ws1"); err != nil {
		t.Fatal(err)
	}
	if n := looseObjects(t, e, repo); n != 0 {
		t.Errorf("loose objects after a compaction: %d, want 0", n)
	}
	if _, catErr := e.git(ctx, repo, "cat-file", "-e", unreachable); catErr != nil {
		t.Errorf("unreachable commit gone after a compaction: %v", catErr)
	}
	if _, revErr := e.git(ctx, repo, "rev-list", "--objects", "refs/aether/held/run-held"); revErr != nil {
		t.Errorf("objects refs/aether/held/run-held reaches after the compaction: %v", revErr)
	}
}

// pack-refs holds packed-refs.lock, which every ref deletion takes, and
// reflog expire holds each ref's lock while it walks that ref's history.
// The compaction runs neither.
func TestCompactionLeavesRefsAndReflogsAlone(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	commit := writeLooseCommit(t, e, repo, "refs/aether/held/run-held", "held", compactLoose)
	identity := append(e.gitEnv(), "GIT_AUTHOR_NAME=Compact Test", "GIT_AUTHOR_EMAIL=compact@example.test",
		"GIT_COMMITTER_NAME=Compact Test", "GIT_COMMITTER_EMAIL=compact@example.test")
	gone, err := e.gitIn(ctx, repo, identity, "commit-tree", "-m", "gone", "4b825dc642cb6eb9a060e54bf8d69288fbee4904")
	if err != nil {
		t.Fatal(err)
	}
	// Reflog entries from 1970, which reflog expire would drop: one for a
	// commit the branch's tip does not reach and one for its tip.
	old := "0000000000000000000000000000000000000000 " + gone + " Compact Test <compact@example.test> 1 +0000\tunreachable\n" +
		gone + " " + commit + " Compact Test <compact@example.test> 2 +0000\tbackdated\n"
	logs := filepath.Join(repo, "logs", "refs", "heads", "kept")
	if err = os.MkdirAll(filepath.Dir(logs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(logs, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = e.git(ctx, repo, "update-ref", "--no-deref", "refs/heads/kept", commit); err != nil {
		t.Fatal(err)
	}
	if err = e.compactRepo(ctx, "ws1"); err != nil {
		t.Fatal(err)
	}
	if n := looseObjects(t, e, repo); n != 0 {
		t.Fatalf("loose objects after a compaction: %d, want 0", n)
	}
	if !exists(filepath.Join(repo, "refs", "aether", "held", "run-held")) {
		t.Error("the compaction packed refs/aether/held/run-held")
	}
	log, err := os.ReadFile(logs)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"unreachable", "backdated"} {
		if !strings.Contains(string(log), "\t"+entry+"\n") {
			t.Errorf("reflog of refs/heads/kept after a compaction = %q, want its 1970 %s entry", log, entry)
		}
	}
}

func TestLaunchClonesSurviveACompaction(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	base, err := e.git(ctx, repo, "rev-parse", "main")
	if err != nil {
		t.Fatal(err)
	}
	var clones atomic.Int64
	for round := range 3 {
		writeLooseCommit(t, e, repo, fmt.Sprintf("refs/aether/held/round-%d", round), fmt.Sprintf("round %d", round), compactLoose)
		compacted := make(chan struct{})
		var compactErr error
		go func() {
			compactErr = e.compactRepo(ctx, "ws1")
			close(compacted)
		}()
		var launches sync.WaitGroup
		for worker := range 4 {
			launches.Go(func() {
				for {
					select {
					case <-compacted:
						return
					default:
					}
					n := clones.Add(1)
					var err error
					if worker%2 == 0 {
						_, _, err = e.CreateRunCheckout(ctx, "ws1", domain.RunID(fmt.Sprintf("run-%d", n)), "main", "launch", "")
					} else {
						err = e.fillPreparedCheckout(ctx, "ws1", repo, base, filepath.Join(t.TempDir(), "prepared"), os.Getuid(), os.Getgid())
					}
					if err != nil {
						t.Errorf("round %d, clone %d during a compaction: %v", round, n, err)
						return
					}
				}
			})
		}
		launches.Wait()
		<-compacted
		if compactErr != nil {
			t.Fatal(compactErr)
		}
		if n := looseObjects(t, e, repo); n != 0 {
			t.Fatalf("round %d: %d loose objects after the compaction", round, n)
		}
		if t.Failed() {
			return
		}
	}
	t.Logf("%d clones ran during the compactions", clones.Load())
}

// heldGCEngine is an engine whose git gc and pack-objects, once started,
// write started and wait for release to exist; a signal ends the wait.
func heldGCEngine(t *testing.T) (e *Engine, started, release string) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	started, release = filepath.Join(bin, "started"), filepath.Join(bin, "release")
	wrapper := "#!/bin/sh\nfor arg in \"$@\"; do\n\tcase \"$arg\" in gc | pack-objects)\n" +
		"\t\t: > '" + started + "'\n" +
		"\t\twhile [ ! -e '" + release + "' ]; do sleep 0.05; done\n" +
		"\tesac\ndone\nexec '" + realGit + "' \"$@\"\n"
	gitPath := filepath.Join(bin, "git")
	if err = os.WriteFile(gitPath, []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	e, err = New(Config{ReposDir: filepath.Join(data, "repos"), CheckoutsDir: filepath.Join(data, "checkouts"), GitPath: gitPath})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	return e, started, release
}

// heldCompaction starts a compaction of ws1, which has loose objects to
// pack, and returns once its pack-objects waits.
func heldCompaction(t *testing.T, e *Engine, started string) <-chan error {
	t.Helper()
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	writeLooseCommit(t, e, repo, "refs/heads/loose", "loose", compactLoose)
	compacted := make(chan error, 1)
	go func() { compacted <- e.compactRepo(t.Context(), "ws1") }()
	waitFor(t, "the compaction's pack-objects", func() bool { return exists(started) })
	return compacted
}

// A compaction holds the evidence prune's locks: launches in its own
// workspace wait for it, launches in others do not.
func TestCompactionHoldsBackOnlyItsWorkspacesLaunches(t *testing.T) {
	e, started, release := heldGCEngine(t)
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	seedEvidenceWorkspace(t, e, "ws2")
	compacted := heldCompaction(t, e, started)
	sameWorkspace := make(chan error, 1)
	go func() {
		_, _, launchErr := e.CreateRunCheckout(ctx, "ws1", "run-ws1", "main", "launch", "")
		sameWorkspace <- launchErr
	}()
	otherWorkspace := make(chan error, 1)
	go func() {
		_, _, launchErr := e.CreateRunCheckout(ctx, "ws2", "run-ws2", "main", "launch", "")
		otherWorkspace <- launchErr
	}()
	select {
	case launchErr := <-otherWorkspace:
		if launchErr != nil {
			t.Fatalf("launch in another workspace during a compaction: %v", launchErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a launch in another workspace waited for this workspace's compaction")
	}
	select {
	case launchErr := <-sameWorkspace:
		t.Fatalf("a launch cloned the workspace while its compaction ran (error %v)", launchErr)
	default:
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-compacted; err != nil {
		t.Fatal(err)
	}
	if launchErr := <-sameWorkspace; launchErr != nil {
		t.Fatalf("launch after the compaction: %v", launchErr)
	}
}

// File saves, mirror refreshes and evidence captures in every workspace
// wait for a compaction's fileWriteMu, so its time limit bounds that wait:
// a git that outlives it gets SIGTERM, then SIGKILL processGroupKillDelay
// later.
func TestCompactionHoldsFileWritesForAtMostItsLimit(t *testing.T) {
	e, started, _ := heldGCEngine(t)
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	seedEvidenceWorkspace(t, e, "ws2")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	writeLooseCommit(t, e, repo, "refs/heads/loose", "loose", compactLoose)
	const limit = time.Second
	e.mu.Lock()
	e.compactions.delay, e.compactions.timeout = 0, limit
	e.mu.Unlock()
	e.compactAfterWrite("ws1")
	waitFor(t, "the compaction's pack-objects", func() bool { return exists(started) })
	begun := time.Now()
	if _, err = e.FilesWrite(ctx, "ws2", "", "main", "saved.txt", []byte("saved\n"), "", domain.GitIdentity{Name: "Ada", Email: "ada@example.test"}, nil); err != nil {
		t.Fatal(err)
	}
	if waited, bound := time.Since(begun), limit+processGroupKillDelay+2*time.Second; waited > bound {
		t.Fatalf("a file save waited %v for a compaction limited to %v, want at most %v", waited, limit, bound)
	}
	if n := looseObjects(t, e, repo); n < compactLoose {
		t.Fatalf("a compaction stopped at its limit packed loose objects: %d left", n)
	}
}

// A compaction deletes no object, so a checkout removed while one runs
// borrows its fork point from the workspace repository as at any other
// time; the removal waits for the compaction's repoMaintenanceMu.
func TestHistoryDetachedAfterACompactionBorrowsTheForkPoint(t *testing.T) {
	e, started, release := heldGCEngine(t)
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "share", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(checkout, "notes.txt"), []byte("notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tree, err := e.writeSnapshotTreeLocked(ctx, "run1", checkout)
	if err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath("run1")
	if err != nil {
		t.Fatal(err)
	}
	compacted := heldCompaction(t, e, started)
	removed := make(chan error, 1)
	go func() { removed <- e.RemoveRunCheckout(ctx, "run1") }()
	if err = os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = <-compacted; err != nil {
		t.Fatal(err)
	}
	if err = <-removed; err != nil {
		t.Fatalf("checkout removal: %v", err)
	}
	if !exists(filepath.Join(store, "objects", "info", "alternates")) {
		t.Error("history detached around a compaction does not borrow from the workspace repository")
	}
	if _, pinErr := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", historyPinRoot+"run1"); pinErr != nil {
		t.Errorf("history detached around a compaction has no pin: %v", pinErr)
	}
	if _, revErr := e.git(ctx, store, "rev-list", "--objects", tree); revErr != nil {
		t.Fatalf("the detached history cannot read its snapshot after the compaction: %v", revErr)
	}
}

func TestWritesAroundACompactionLoseNothing(t *testing.T) {
	e := newUnitEngine(t)
	// The writes below would otherwise keep the repository from being idle.
	e.mu.Lock()
	e.compactions.delay = 0
	e.mu.Unlock()
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "publish", "")
	if err != nil {
		t.Fatal(err)
	}
	gitFileTest(t, checkout, "config", "user.name", "Compact Test")
	gitFileTest(t, checkout, "config", "user.email", "compact@example.test")
	revision := ""
	for round := range 3 {
		writeLooseCommit(t, e, repo, fmt.Sprintf("refs/aether/held/round-%d", round), fmt.Sprintf("round %d", round), compactLoose)
		compacted := make(chan error, 1)
		go func() { compacted <- e.compactRepo(ctx, "ws1") }()
		var saved, published string
		for n, done := 0, false; !done; n++ {
			select {
			case err = <-compacted:
				if err != nil {
					t.Fatal(err)
				}
				done = true
			default:
			}
			content := fmt.Sprintf("round %d save %d\n", round, n)
			written, saveErr := e.FilesWrite(ctx, "ws1", "", "main", "saved.txt", []byte(content), revision, domain.GitIdentity{Name: "Ada", Email: "ada@example.test"}, nil)
			if saveErr != nil {
				t.Fatalf("file save around a compaction: %v", saveErr)
			}
			revision, saved = written.Revision, content
			if err = os.WriteFile(filepath.Join(checkout, "work.txt"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			gitFileTest(t, checkout, "add", "-A")
			gitFileTest(t, checkout, "commit", "-q", "-m", content)
			if published, err = e.PublishRunBranch(ctx, "run1"); err != nil {
				t.Fatalf("publish around a compaction: %v", err)
			}
		}
		if got, showErr := e.git(ctx, repo, "show", "main:saved.txt"); showErr != nil || got+"\n" != saved {
			t.Fatalf("main:saved.txt = %q (%v), want the last save %q", got, showErr, saved)
		}
		if tip, revErr := e.git(ctx, repo, "rev-parse", "refs/heads/"+branch); revErr != nil || tip != published {
			t.Fatalf("session branch = %q (%v), want the last publish %s", tip, revErr, published)
		}
		if _, fsckErr := e.git(ctx, repo, "fsck", "--connectivity-only", "--no-dangling"); fsckErr != nil {
			t.Fatalf("fsck after round %d: %v", round, fsckErr)
		}
	}
}

// A write restarts the compaction's wait: it runs once its repository had
// no write for the whole delay.
func TestAWritePutsOffTheCompaction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		data := t.TempDir()
		e, err := New(Config{ReposDir: filepath.Join(data, "repos"), CheckoutsDir: filepath.Join(data, "checkouts")})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = e.Close() }()
		start := time.Now()
		var ran []time.Duration
		e.mu.Lock()
		delay := e.compactions.delay
		e.compactions.run = func(context.Context, domain.WorkspaceID) error {
			ran = append(ran, time.Since(start))
			return nil
		}
		e.mu.Unlock()
		e.compactAfterWrite("ws1")
		time.Sleep(delay / 2)
		e.compactAfterWrite("ws1")
		time.Sleep(delay + time.Second)
		synctest.Wait()
		e.mu.Lock()
		defer e.mu.Unlock()
		if want := delay / 2 * 3; len(ran) != 1 || ran[0] != want {
			t.Fatalf("compactions ran at %v after the first write, want one at %v", ran, want)
		}
	})
}
