package gitengine

import (
	"bytes"
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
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

// writeLooseCommit writes, as loose objects, a commit whose tree holds
// others blobs, and more until at least in17 of them land in objects/17,
// the directory git gc --auto counts against gc.auto, and points ref at
// it. 28 files there pass the default gc.auto of 6700 (builtin/gc.c,
// too_many_loose_objects).
func writeLooseCommit(t *testing.T, e *Engine, repo, ref, tag string, in17, others int) string {
	t.Helper()
	ctx := t.Context()
	var stream bytes.Buffer
	stream.WriteString("commit refs/heads/main\ncommitter Compact Test <compact@example.test> 0 +0000\ndata 6\nloose\n")
	for i, found := 0, 0; found < in17 || i < others; i++ {
		data := fmt.Sprintf("%s blob %d\n", tag, i)
		sum := sha1.Sum([]byte("blob " + strconv.Itoa(len(data)) + "\x00" + data))
		if sum[0] != 0x17 && i >= others {
			continue
		}
		if sum[0] == 0x17 {
			found++
		}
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

func TestWritesCompactTheWorkspaceRepository(t *testing.T) {
	e := newUnitEngine(t)
	e.mu.Lock()
	e.gcDelay = 20 * time.Millisecond
	e.mu.Unlock()
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	pinned := writeLooseCommit(t, e, repo, historyPinRoot+"run-old", "pinned", 20, 200)
	held := writeLooseCommit(t, e, repo, "refs/aether/held/run-held", "held", 20, 200)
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
	for deadline := time.Now().Add(60 * time.Second); looseObjects(t, e, repo) >= 100; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("loose objects 60 s after a publish: %d (before it: %d), want them packed", looseObjects(t, e, repo), before)
		}
	}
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
	// it without copying it, so the compaction prunes nothing.
	for name, id := range map[string]string{"pinned commit": pinned, "held commit": held, "young unreachable blob": young, "unreachable blob three weeks old": old} {
		if _, catErr := e.git(ctx, repo, "cat-file", "-e", id); catErr != nil {
			t.Errorf("%s %s is gone after the compaction: %v", name, id, catErr)
		}
	}
}

// git maintenance run is explicit, so maintenance.auto=false in gitEnv,
// which only stops the maintenance fetch and push would start, does not
// stop it (run-command.c, run_auto_maintenance).
func TestCompactionRunsTheGCAndTheLooseObjectsTask(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	// 7,000 loose objects no ref reaches, and some a loose ref does.
	unreachable := writeLooseCommit(t, e, repo, "refs/heads/gone", "gone", 40, 7000)
	if _, err = e.git(ctx, repo, "update-ref", "-d", "refs/heads/gone"); err != nil {
		t.Fatal(err)
	}
	writeLooseCommit(t, e, repo, "refs/aether/held/run-held", "held", 1, 200)
	if err = e.compactRepo(ctx, "ws1"); err != nil {
		t.Fatal(err)
	}
	if n := looseObjects(t, e, repo); n != 0 {
		t.Errorf("loose objects after a compaction: %d, want 0", n)
	}
	// Only the loose-objects task packs an unreachable object.
	if exists(filepath.Join(repo, "objects", unreachable[:2], unreachable[2:])) {
		t.Error("the unreachable object is still loose: the loose-objects task did not pack it, or prune-packed did not delete its loose copy")
	}
	if _, catErr := e.git(ctx, repo, "cat-file", "-e", unreachable); catErr != nil {
		t.Errorf("unreachable object gone after a compaction: %v", catErr)
	}
	// Only git gc writes a commit-graph.
	if !exists(filepath.Join(repo, "objects", "info", "commit-graph")) {
		t.Error("no objects/info/commit-graph after a compaction: git gc did not run")
	}
	if _, revErr := e.git(ctx, repo, "rev-list", "--objects", "refs/aether/held/run-held"); revErr != nil {
		t.Errorf("objects refs/aether/held/run-held reaches after the compaction: %v", revErr)
	}
}

// pack-refs holds packed-refs.lock, which every ref deletion takes, and
// reflog expire holds each ref's lock while it walks that ref's history;
// a ref update waits 100 ms for it (core.filesRefLockTimeout). The
// compaction runs neither, so no ref update waits for it.
func TestCompactionLeavesRefsAndReflogsAlone(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	commit := writeLooseCommit(t, e, repo, "refs/aether/held/run-held", "held", 40, 200)
	identity := append(e.gitEnv(), "GIT_AUTHOR_NAME=Compact Test", "GIT_AUTHOR_EMAIL=compact@example.test",
		"GIT_COMMITTER_NAME=Compact Test", "GIT_COMMITTER_EMAIL=compact@example.test")
	gone, err := e.gitIn(ctx, repo, identity, "commit-tree", "-m", "gone", "4b825dc642cb6eb9a060e54bf8d69288fbee4904")
	if err != nil {
		t.Fatal(err)
	}
	// Reflog entries from 1970, which reflog expire would drop: one for a
	// commit the branch's tip does not reach (gc.reflogExpireUnreachable)
	// and one for its tip (gc.reflogExpire).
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
	if !exists(filepath.Join(repo, "objects", "info", "commit-graph")) {
		t.Fatal("no objects/info/commit-graph after a compaction: git gc did not run")
	}
	if !exists(filepath.Join(repo, "refs", "aether", "held", "run-held")) {
		t.Error("the compaction packed refs/aether/held/run-held: pack-refs ran")
	}
	log, err := os.ReadFile(logs)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"unreachable", "backdated"} {
		if !strings.Contains(string(log), "\t"+entry+"\n") {
			t.Errorf("reflog of refs/heads/kept after a compaction = %q, want its 1970 %s entry: reflog expire ran", log, entry)
		}
	}
}

func TestCompactionReportsAStaleMaintenanceLock(t *testing.T) {
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(repo, "objects", "maintenance.lock")
	if err = os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = e.compactRepo(t.Context(), "ws1"); err == nil || !strings.Contains(err.Error(), lock) {
		t.Fatalf("compaction with a stale %s: %v, want an error naming it", lock, err)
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
	for round := range 5 {
		writeLooseCommit(t, e, repo, fmt.Sprintf("refs/aether/held/round-%d", round), fmt.Sprintf("round %d", round), 40, 3000)
		before := looseObjects(t, e, repo)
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
		if after := looseObjects(t, e, repo); after >= before/10 {
			t.Fatalf("round %d: loose objects %d before the compaction, %d after; it did not pack them", round, before, after)
		}
		if t.Failed() {
			return
		}
	}
	t.Logf("%d clones ran during the compactions", clones.Load())
}

// heldGCEngine is an engine whose git gc, once started, writes started and
// waits for release to exist.
func heldGCEngine(t *testing.T) (e *Engine, started, release string) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	started, release = filepath.Join(bin, "started"), filepath.Join(bin, "release")
	wrapper := "#!/bin/sh\nfor arg in \"$@\"; do\n\tcase \"$arg\" in gc | maintenance)\n" +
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

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestCompactionHoldsBackOnlyItsWorkspacesLaunches(t *testing.T) {
	e, started, release := heldGCEngine(t)
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	seedEvidenceWorkspace(t, e, "ws2")

	compacted := make(chan error, 1)
	go func() { compacted <- e.compactRepo(ctx, "ws1") }()
	for deadline := time.Now().Add(10 * time.Second); !exists(started); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the compaction never started git gc")
		}
	}
	sameWorkspace := make(chan error, 1)
	go func() {
		_, _, launchErr := e.CreateRunCheckout(ctx, "ws1", "run-ws1", "main", "launch", "")
		sameWorkspace <- launchErr
	}()
	// git gc keeps every object younger than two weeks and every ref, so a
	// file save, here or in another workspace, need not wait for it.
	others := map[string]func() error{
		"a launch in another workspace": func() error {
			_, _, launchErr := e.CreateRunCheckout(ctx, "ws2", "run-ws2", "main", "launch", "")
			return launchErr
		},
		"a file save in another workspace": func() error {
			_, saveErr := e.FilesWrite(ctx, "ws2", "", "main", "saved.txt", []byte("saved\n"), "", domain.GitIdentity{Name: "Ada", Email: "ada@example.test"}, nil)
			return saveErr
		},
		"a file save in the compacting workspace": func() error {
			_, saveErr := e.FilesWrite(ctx, "ws1", "", "main", "saved.txt", []byte("saved\n"), "", domain.GitIdentity{Name: "Ada", Email: "ada@example.test"}, nil)
			return saveErr
		},
	}
	for what, do := range others {
		done := make(chan error, 1)
		go func() { done <- do() }()
		select {
		case doErr := <-done:
			if doErr != nil {
				t.Errorf("%s during a compaction: %v", what, doErr)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("%s waited for the compaction", what)
		}
	}
	select {
	case launchErr := <-sameWorkspace:
		t.Fatalf("a launch cloned the workspace while its compaction ran (error %v)", launchErr)
	case compactErr := <-compacted:
		t.Fatalf("the compaction finished before git gc was released: %v", compactErr)
	default:
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if compactErr := <-compacted; compactErr != nil {
		t.Fatal(compactErr)
	}
	if launchErr := <-sameWorkspace; launchErr != nil {
		t.Fatalf("launch after the compaction: %v", launchErr)
	}
}

// A compaction deletes no object, so a checkout removed while one runs
// borrows its fork point from the workspace repository as at any other
// time, without waiting for it.
func TestHistoryDetachedDuringACompactionBorrowsTheForkPoint(t *testing.T) {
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
	writeLooseCommit(t, e, repo, "refs/aether/held/run-held", "held", 40, 3000)
	before := looseObjects(t, e, repo)

	compacted := make(chan error, 1)
	go func() { compacted <- e.compactRepo(ctx, "ws1") }()
	for deadline := time.Now().Add(10 * time.Second); !exists(started); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the compaction never started git maintenance")
		}
	}
	removed := make(chan error, 1)
	go func() { removed <- e.RemoveRunCheckout(ctx, "run1") }()
	select {
	case removeErr := <-removed:
		if removeErr != nil {
			t.Fatalf("checkout removal during a compaction: %v", removeErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a checkout removal waited for the compaction")
	}
	if !exists(filepath.Join(store, "objects", "info", "alternates")) {
		t.Error("history detached during a compaction does not borrow from the workspace repository")
	}
	if _, pinErr := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", historyPinRoot+"run1"); pinErr != nil {
		t.Errorf("history detached during a compaction has no pin: %v", pinErr)
	}
	if err = os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = <-compacted; err != nil {
		t.Fatal(err)
	}
	if after := looseObjects(t, e, repo); after >= before/10 {
		t.Fatalf("loose objects %d before the compaction, %d after; it did not pack them", before, after)
	}
	if _, revErr := e.git(ctx, store, "rev-list", "--objects", tree); revErr != nil {
		t.Fatalf("the detached history cannot read its snapshot after the compaction: %v", revErr)
	}
}

func TestCompactionHoldsBackNoOtherWorkspace(t *testing.T) {
	e, started, release := heldGCEngine(t)
	ctx := t.Context()
	for _, ws := range []domain.WorkspaceID{"ws1", "ws2", "ws3"} {
		seedEvidenceWorkspace(t, e, ws)
	}
	compacted := make(chan error, 1)
	go func() { compacted <- e.compactRepo(ctx, "ws1") }()
	for deadline := time.Now().Add(10 * time.Second); !exists(started); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the compaction never started git gc")
		}
	}
	// An evidence removal takes fileWriteMu and then repoMaintenanceMu, so
	// if either waited for the compaction, every file save would wait too.
	removedEvidence := make(chan error, 1)
	go func() { removedEvidence <- e.RemoveEvidence(ctx, "ws2", "packet-a") }()
	time.Sleep(100 * time.Millisecond)
	saved := make(chan error, 1)
	go func() {
		_, saveErr := e.FilesWrite(ctx, "ws3", "", "main", "saved.txt", []byte("saved\n"), "", domain.GitIdentity{Name: "Ada", Email: "ada@example.test"}, nil)
		saved <- saveErr
	}()
	for what, done := range map[string]chan error{"an evidence removal in another workspace": removedEvidence, "a file save in a third workspace": saved} {
		select {
		case doneErr := <-done:
			if doneErr != nil {
				t.Errorf("%s during a compaction: %v", what, doneErr)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("%s waited for the compaction", what)
		}
	}
	// A workspace deletion runs under sshd's authorizationMu, which every
	// launch takes, so it refuses at once instead of waiting.
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	for what, remove := range map[string]func() error{
		"reserving its removal": func() error {
			_, reserveErr := e.ReserveWorkspaceRepoRemoval("ws1")
			return reserveErr
		},
		"removing it": func() error { return e.RemoveWorkspaceRepo(ctx, "ws1") },
	} {
		removed := make(chan error, 1)
		go func() { removed <- remove() }()
		select {
		case removeErr := <-removed:
			if !errors.Is(removeErr, ErrRepoBusy) {
				t.Errorf("%s while its compaction runs: %v, want ErrRepoBusy", what, removeErr)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("%s waited for the compaction", what)
		}
	}
	if !isBareRepo(repo) {
		t.Fatal("the workspace repository was removed while its compaction ran")
	}
	if err = os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = <-compacted; err != nil {
		t.Fatal(err)
	}
	// Reserved, the repository gets no compaction until it is removed.
	releaseRemoval, err := e.ReserveWorkspaceRepoRemoval("ws1")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseRemoval()
	if err = os.Remove(started); err != nil {
		t.Fatal(err)
	}
	if err = e.compactRepo(ctx, "ws1"); !errors.Is(err, errRepoRemoving) || exists(started) {
		t.Fatalf("compaction of a repository reserved for removal: %v (git ran: %v), want errRepoRemoving and no git", err, exists(started))
	}
	if err = e.RemoveWorkspaceRepo(ctx, "ws1"); err != nil {
		t.Fatal(err)
	}
}

// A push, a session's publish and a prepared VM checkout run while a
// compaction holds the workspace: the first two move objects in, and so
// wait for it; the last only reads, under the member's cache lock, and
// must not.
func TestCompactionHoldsBackWritesButNotPreparedCheckouts(t *testing.T) {
	e, started, release := heldGCEngine(t)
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
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "publish", "")
	if err != nil {
		t.Fatal(err)
	}
	gitFileTest(t, checkout, "config", "user.name", "Compact Test")
	gitFileTest(t, checkout, "config", "user.email", "compact@example.test")
	if err = os.WriteFile(filepath.Join(checkout, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitFileTest(t, checkout, "add", "-A")
	gitFileTest(t, checkout, "commit", "-q", "-m", "work")

	compacted := make(chan error, 1)
	go func() { compacted <- e.compactRepo(ctx, "ws1") }()
	for deadline := time.Now().Add(10 * time.Second); !exists(started); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the compaction never started git gc")
		}
	}
	prepared := make(chan error, 1)
	go func() {
		prepared <- e.fillPreparedCheckout(ctx, "ws1", repo, base, filepath.Join(t.TempDir(), "prepared"), os.Getuid(), os.Getgid())
	}()
	select {
	case prepErr := <-prepared:
		if prepErr != nil {
			t.Errorf("prepared checkout during a compaction: %v", prepErr)
		}
	case <-time.After(10 * time.Second):
		t.Error("a prepared VM checkout waited for the compaction")
	}
	published := make(chan error, 1)
	go func() {
		_, publishErr := e.PublishRunBranch(ctx, "run1")
		published <- publishErr
	}()
	// receive-pack advertises the repository's refs as soon as it starts.
	advertised := make(chan struct{})
	pushIn, pushInW := io.Pipe()
	pushOutR, pushOut := io.Pipe()
	pushed := make(chan error, 1)
	go func() {
		_, pushErr := e.ReceivePack(ctx, "ws1", pushIn, pushOut, io.Discard)
		_ = pushOut.Close()
		pushed <- pushErr
	}()
	go func() {
		buf := make([]byte, 1)
		if _, readErr := pushOutR.Read(buf); readErr == nil {
			close(advertised)
		}
		_, _ = io.Copy(io.Discard, pushOutR)
	}()
	time.Sleep(300 * time.Millisecond)
	select {
	case publishErr := <-published:
		t.Fatalf("a publish moved objects in while the compaction ran (error %v)", publishErr)
	case <-advertised:
		t.Fatal("receive-pack started while the compaction ran")
	default:
	}
	if err = os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = <-compacted; err != nil {
		t.Fatal(err)
	}
	if err = <-published; err != nil {
		t.Fatalf("publish after the compaction: %v", err)
	}
	select {
	case <-advertised:
	case <-time.After(10 * time.Second):
		t.Fatal("receive-pack did not start after the compaction")
	}
	// A flush packet: the client pushes nothing.
	if _, err = pushInW.Write([]byte("0000")); err != nil {
		t.Fatal(err)
	}
	_ = pushInW.Close()
	if err = <-pushed; err != nil {
		t.Fatal(err)
	}
}

func TestWritesDuringACompactionLoseNothing(t *testing.T) {
	e := newUnitEngine(t)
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
		writeLooseCommit(t, e, repo, fmt.Sprintf("refs/aether/held/round-%d", round), fmt.Sprintf("round %d", round), 40, 3000)
		before := looseObjects(t, e, repo)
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
				t.Fatalf("file save during a compaction: %v", saveErr)
			}
			revision = written.Revision
			saved = content
			if err = os.WriteFile(filepath.Join(checkout, "work.txt"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			gitFileTest(t, checkout, "add", "-A")
			gitFileTest(t, checkout, "commit", "-q", "-m", content)
			if published, err = e.PublishRunBranch(ctx, "run1"); err != nil {
				t.Fatalf("publish during a compaction: %v", err)
			}
		}
		if after := looseObjects(t, e, repo); after >= before/10 {
			t.Fatalf("round %d: loose objects %d before the compaction, %d after", round, before, after)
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

func TestAWriteDoesNotPutOffAWaitingCompaction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		data := t.TempDir()
		e, err := New(Config{ReposDir: filepath.Join(data, "repos"), CheckoutsDir: filepath.Join(data, "checkouts")})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = e.Close() }()
		const delay = time.Second
		start := time.Now()
		var ran []time.Duration
		e.mu.Lock()
		e.gcDelay = delay
		e.compactions.run = func(context.Context, domain.WorkspaceID) error {
			ran = append(ran, time.Since(start))
			return nil
		}
		e.mu.Unlock()
		e.compactAfterWrite("ws1")
		time.Sleep(delay / 2)
		e.compactAfterWrite("ws1")
		// A write that restarted the wait would start the gc a whole wait
		// after itself, so a steady stream of writes would put it off for
		// ever.
		time.Sleep(delay)
		synctest.Wait()
		e.mu.Lock()
		defer e.mu.Unlock()
		if len(ran) != 1 || ran[0] != delay {
			t.Fatalf("compactions ran at %v after the first write, want one at %v", ran, delay)
		}
	})
}
