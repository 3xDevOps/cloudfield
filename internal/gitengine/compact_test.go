package gitengine

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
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

func TestStartupCompactionPacksLooseObjectsAndKeepsThemAll(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	pinned := writeLooseCommit(t, e, repo, historyPinRoot+"run-old", "pinned", compactLoose/2)
	held := writeLooseCommit(t, e, repo, "refs/aether/held/run-held", "held", compactLoose/2)
	gone := writeLooseCommit(t, e, repo, "refs/heads/gone", "gone", 100)
	if _, err = e.git(ctx, repo, "update-ref", "-d", "refs/heads/gone"); err != nil {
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
	// A reflog entry from 1970 for a commit the tip does not reach, which
	// reflog expire would drop.
	logs := filepath.Join(repo, "logs", "refs", "heads", "kept")
	if err = os.MkdirAll(filepath.Dir(logs), 0o755); err != nil {
		t.Fatal(err)
	}
	entry := "0000000000000000000000000000000000000000 " + gone + " Compact Test <compact@example.test> 1 +0000\tunreachable\n"
	if err = os.WriteFile(logs, []byte(entry), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = e.git(ctx, repo, "update-ref", "--no-deref", "refs/heads/kept", held); err != nil {
		t.Fatal(err)
	}
	before := looseObjects(t, e, repo)

	e.CompactWorkspaceRepos(ctx, []domain.WorkspaceID{"ws1"})

	if n := looseObjects(t, e, repo); n != 0 {
		t.Fatalf("loose objects after the compaction: %d (before it: %d), want 0", n, before)
	}
	for name, id := range map[string]string{"pinned commit": pinned, "held commit": held, "unreachable commit": gone, "unreachable blob three weeks old": old} {
		if _, catErr := e.git(ctx, repo, "cat-file", "-e", id); catErr != nil {
			t.Errorf("%s %s is gone after the compaction: %v", name, id, catErr)
		}
	}
	for _, ref := range []string{historyPinRoot + "run-old", "refs/aether/held/run-held"} {
		if _, revErr := e.git(ctx, repo, "rev-list", "--objects", ref); revErr != nil {
			t.Errorf("objects %s reaches after the compaction: %v", ref, revErr)
		}
	}
	if !exists(filepath.Join(repo, "refs", "aether", "held", "run-held")) {
		t.Error("the compaction packed refs/aether/held/run-held")
	}
	if log, readErr := os.ReadFile(logs); readErr != nil || !strings.Contains(string(log), "\tunreachable\n") {
		t.Errorf("reflog of refs/heads/kept after the compaction = %q (%v), want its 1970 entry", log, readErr)
	}
	if _, fsckErr := e.git(ctx, repo, "fsck", "--connectivity-only", "--no-dangling"); fsckErr != nil {
		t.Fatal(fsckErr)
	}
}

// Fewer than compactLoose loose objects, such as the tail a batch leaves,
// wait for the next start.
func TestStartupCompactionLeavesFewLooseObjectsForTheNextStart(t *testing.T) {
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	writeLooseCommit(t, e, repo, "refs/heads/few", "few", compactLoose-100)
	before := looseObjects(t, e, repo)
	e.CompactWorkspaceRepos(t.Context(), []domain.WorkspaceID{"ws1"})
	if n := looseObjects(t, e, repo); n != before {
		t.Fatalf("loose objects after the compaction: %d, want the %d left for the next start", n, before)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// A server start waits for the compaction of each repository at most
// compactRepoLimit and for all of them compactBudget. A stopped compaction
// leaves no partial pack behind, and the next start finds no scratch.
func TestStartupCompactionKeepsToItsBudget(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	// pack-objects writes its whole pack and then outlives every limit.
	wrapper := "#!/bin/sh\nfor arg in \"$@\"; do\n\tif [ \"$arg\" = pack-objects ]; then\n" +
		"\t\t'" + realGit + "' \"$@\" || exit\n\t\texec sleep 60\n\tfi\ndone\nexec '" + realGit + "' \"$@\"\n"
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
	const limit, budget = time.Second, 1500 * time.Millisecond
	e.compactRepoLimit, e.compactBudget = limit, budget
	var workspaces []domain.WorkspaceID
	loose := map[domain.WorkspaceID]int{}
	for i := range 5 {
		ws := domain.WorkspaceID(fmt.Sprintf("ws%d", i))
		seedEvidenceWorkspace(t, e, ws)
		repo, repoErr := e.repoPath(ws)
		if repoErr != nil {
			t.Fatal(repoErr)
		}
		writeLooseCommit(t, e, repo, "refs/heads/loose", "loose", compactLoose)
		workspaces, loose[ws] = append(workspaces, ws), looseObjects(t, e, repo)
	}
	stale := filepath.Join(data, "repos", compactScratch+"stale")
	if err = os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}

	began := time.Now()
	e.CompactWorkspaceRepos(t.Context(), workspaces)
	if took := time.Since(began); took > budget+time.Second {
		t.Fatalf("the start's compaction took %v, want at most its %v budget and a second to stop", took, budget)
	}
	scratches, err := filepath.Glob(filepath.Join(data, "repos", compactScratch+"*"))
	if err != nil || len(scratches) != 0 {
		t.Fatalf("scratch directories after the compaction: %v (%v), want none", scratches, err)
	}
	for _, ws := range workspaces {
		repo, repoErr := e.repoPath(ws)
		if repoErr != nil {
			t.Fatal(repoErr)
		}
		if n := looseObjects(t, e, repo); n != loose[ws] {
			t.Errorf("%s: %d loose objects after a stopped compaction, want the %d it had", ws, n, loose[ws])
		}
		temporary, globErr := filepath.Glob(filepath.Join(repo, "objects", "pack", "tmp_*"))
		if globErr != nil || len(temporary) != 0 {
			t.Errorf("%s: temporary pack files after a stopped compaction: %v (%v)", ws, temporary, globErr)
		}
		if _, fsckErr := e.git(t.Context(), repo, "fsck", "--connectivity-only", "--no-dangling"); fsckErr != nil {
			t.Errorf("%s: %v", ws, fsckErr)
		}
	}
}

// A batch takes at most compactBatchBytes of loose files, so a repository
// of large loose objects is packed in several packs that each fit the
// time a start gives it, instead of one that never does.
func TestStartupCompactionSplitsBatchesBySize(t *testing.T) {
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	writeLooseCommit(t, e, repo, "refs/heads/loose", "loose", 4*compactLoose)
	_, loose, err := looseObjectIDs(t.Context(), repo, compactBatch, 1<<62)
	if err != nil {
		t.Fatal(err)
	}
	var size int64
	err = filepath.WalkDir(filepath.Join(repo, "objects"), func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || len(filepath.Base(filepath.Dir(path))) != 2 {
			return walkErr
		}
		info, infoErr := d.Info()
		size += info.Size()
		return infoErr
	})
	if err != nil {
		t.Fatal(err)
	}
	packs := func() int {
		matches, globErr := filepath.Glob(filepath.Join(repo, "objects", "pack", "*.pack"))
		if globErr != nil {
			t.Fatal(globErr)
		}
		return len(matches)
	}
	// An object larger than a whole batch stays loose instead of stopping
	// every start.
	content := make([]byte, size/8+1000)
	if _, err = rand.Read(content); err != nil {
		t.Fatal(err)
	}
	huge, err := e.gitInput(t.Context(), repo, e.gitEnv(), content, "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	before := packs()
	e.compactBatchBytes = size / 8
	e.CompactWorkspaceRepos(t.Context(), []domain.WorkspaceID{"ws1"})
	if !exists(filepath.Join(repo, "objects", huge[:2], huge[2:])) {
		t.Error("an object larger than a batch was packed")
	}
	if n := looseObjects(t, e, repo); n >= compactLoose {
		t.Fatalf("%d loose objects of %d left after the compaction", n, loose)
	}
	if made := packs() - before; made < 4 {
		t.Fatalf("the compaction of %d bytes of loose files under a %d-byte batch made %d packs, want at least 4", size, size/8, made)
	}
}
