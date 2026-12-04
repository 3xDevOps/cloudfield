package gitengine

import (
	"bytes"
	"crypto/sha1"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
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
	t.Logf("loose objects before the publish %d, after the compaction %d", before, looseObjects(t, e, repo))
	for _, ref := range []string{historyPinRoot + "run-old", "refs/aether/held/run-held"} {
		if _, revErr := e.git(ctx, repo, "rev-list", "--objects", ref); revErr != nil {
			t.Errorf("objects %s reaches after the compaction: %v", ref, revErr)
		}
	}
	for name, id := range map[string]string{"pinned commit": pinned, "held commit": held, "young unreachable blob": young} {
		if _, catErr := e.git(ctx, repo, "cat-file", "-e", id); catErr != nil {
			t.Errorf("%s %s is gone after the compaction: %v", name, id, catErr)
		}
	}
	if _, catErr := e.git(ctx, repo, "cat-file", "-e", old); catErr == nil {
		t.Errorf("unreachable blob older than gc.pruneExpire survived; the compaction did not prune")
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
	wrapper := "#!/bin/sh\nfor arg in \"$@\"; do\n\tif [ \"$arg\" = gc ]; then\n" +
		"\t\t: > '" + started + "'\n" +
		"\t\twhile [ ! -e '" + release + "' ]; do sleep 0.05; done\n" +
		"\tfi\ndone\nexec '" + realGit + "' \"$@\"\n"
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

// shareHistory checks that the workspace repository holds a fork point and
// then pins it; a gc in between could prune an unreachable one. It cannot
// wait for a compaction, as its callers hold repoMaintenanceMu.
func TestHistorySharingDuringACompactionBorrowsNothing(t *testing.T) {
	e, started, release := heldGCEngine(t)
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := func(run domain.RunID) string {
		checkout, _, launchErr := e.CreateRunCheckout(ctx, "ws1", run, "main", "share", "")
		if launchErr != nil {
			t.Fatal(launchErr)
		}
		if writeErr := os.WriteFile(filepath.Join(checkout, "notes.txt"), []byte(string(run)+"\n"), 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
		if _, treeErr := e.writeSnapshotTreeLocked(ctx, run, checkout); treeErr != nil {
			t.Fatal(treeErr)
		}
		store, storeErr := e.snapshotStorePath(run)
		if storeErr != nil {
			t.Fatal(storeErr)
		}
		return store
	}
	borrows := func(run domain.RunID, store string) bool {
		_, pinErr := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", historyPinRoot+string(run))
		return exists(filepath.Join(store, "objects", "info", "alternates")) || pinErr == nil
	}
	during, after := snapshot("run-during"), snapshot("run-after")

	compacted := make(chan error, 1)
	go func() { compacted <- e.compactRepo(ctx, "ws1") }()
	for deadline := time.Now().Add(10 * time.Second); !exists(started); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the compaction never started git gc")
		}
	}
	removed := make(chan error, 1)
	go func() { removed <- e.RemoveRunCheckout(ctx, "run-during") }()
	select {
	case removeErr := <-removed:
		if removeErr != nil {
			t.Fatalf("checkout removal during a compaction: %v", removeErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a checkout removal waited for the compaction")
	}
	if borrows("run-during", during) {
		t.Fatal("history detached during a compaction borrows from the workspace repository")
	}
	if err = os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = <-compacted; err != nil {
		t.Fatal(err)
	}
	if err = e.RemoveRunCheckout(ctx, "run-after"); err != nil {
		t.Fatal(err)
	}
	if !borrows("run-after", after) {
		t.Fatal("history detached with no compaction running does not borrow the fork point")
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
	// The removal of the compacting workspace's repository waits for the
	// compaction, holding nothing another workspace needs.
	removedRepo := make(chan error, 1)
	go func() { removedRepo <- e.RemoveWorkspaceRepo(ctx, "ws1") }()
	time.Sleep(200 * time.Millisecond)
	select {
	case removeErr := <-removedRepo:
		t.Fatalf("the workspace repository was removed while its compaction ran (error %v)", removeErr)
	default:
	}
	saving := make(chan error, 1)
	go func() {
		_, saveErr := e.FilesWrite(ctx, "ws3", "", "main", "other.txt", []byte("saved\n"), "", domain.GitIdentity{Name: "Ada", Email: "ada@example.test"}, nil)
		saving <- saveErr
	}()
	select {
	case saveErr := <-saving:
		if saveErr != nil {
			t.Errorf("file save while a workspace removal waits for a compaction: %v", saveErr)
		}
	case <-time.After(10 * time.Second):
		t.Error("a file save waited for a workspace removal waiting for a compaction")
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	<-compacted
	if err := <-removedRepo; err != nil {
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
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	gcLog := filepath.Join(bin, "gc.log")
	wrapper := "#!/bin/sh\nfor arg in \"$@\"; do\n\t[ \"$arg\" = --auto ] && date +%s%N >> '" + gcLog + "'\ndone\nexec '" + realGit + "' \"$@\"\n"
	gitPath := filepath.Join(bin, "git")
	if err = os.WriteFile(gitPath, []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	e, err := New(Config{ReposDir: filepath.Join(data, "repos"), CheckoutsDir: filepath.Join(data, "checkouts"), GitPath: gitPath})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	const delay = time.Second
	e.mu.Lock()
	e.gcDelay = delay
	e.mu.Unlock()
	seedEvidenceWorkspace(t, e, "ws1")
	e.compactAfterWrite("ws1")
	time.Sleep(delay / 2)
	second := time.Now()
	e.compactAfterWrite("ws1")
	var log []byte
	for deadline := time.Now().Add(10 * time.Second); len(log) == 0; time.Sleep(10 * time.Millisecond) {
		if log, err = os.ReadFile(gcLog); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("no compaction ran")
		}
	}
	first, _, _ := strings.Cut(string(log), "\n")
	ns, err := strconv.ParseInt(first, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	// A write that restarted the wait would start the gc a whole wait
	// after itself, so a steady stream of writes would put it off for ever.
	if started := time.Unix(0, ns); !started.Before(second.Add(delay)) {
		t.Fatalf("the compaction started %v after the second write, want it within the first write's %v wait", started.Sub(second), delay)
	}
}
