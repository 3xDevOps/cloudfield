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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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

// newCompactEngine is newUnitEngine with a compaction budget a loaded test
// host does not run out of; the tests of the budget set their own.
func newCompactEngine(t *testing.T) *Engine {
	t.Helper()
	e := newUnitEngine(t)
	e.compactBudget = time.Minute
	return e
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
	e := newCompactEngine(t)
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	pinned := writeLooseCommit(t, e, repo, historyPinRoot+"run-old", "pinned", compactLoose/2)
	held := writeLooseCommit(t, e, repo, "refs/cloudfield/held/run-held", "held", compactLoose/2)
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
	for _, ref := range []string{historyPinRoot + "run-old", "refs/cloudfield/held/run-held"} {
		if _, revErr := e.git(ctx, repo, "rev-list", "--objects", ref); revErr != nil {
			t.Errorf("objects %s reaches after the compaction: %v", ref, revErr)
		}
	}
	if !exists(filepath.Join(repo, "refs", "cloudfield", "held", "run-held")) {
		t.Error("the compaction packed refs/cloudfield/held/run-held")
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
	e := newCompactEngine(t)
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

// wrappedGitEngine is an engine whose git runs script for the subcommand sub,
// with "$real" set to the real git, and the real git otherwise.
func wrappedGitEngine(t *testing.T, sub, script string) (*Engine, string) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	wrapper := "#!/bin/sh\nreal='" + realGit + "'\nfor arg in \"$@\"; do\n\tif [ \"$arg\" = " + sub + " ]; then\n" + script + "\n\tfi\ndone\nexec \"$real\" \"$@\"\n"
	gitPath := filepath.Join(bin, "git")
	if err = os.WriteFile(gitPath, []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	e, err := newConfiguredEngine(Config{ReposDir: filepath.Join(data, "repos"), CheckoutsDir: filepath.Join(data, "checkouts"), GitPath: gitPath})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	return e, bin
}

// A start waits for compaction at most compactBudget. A stopped
// compaction leaves no partial pack behind and the next start finds no
// scratch; the run still counts for the day.
func TestStartupCompactionKeepsToItsBudget(t *testing.T) {
	// pack-objects writes its whole pack and then outlives the budget.
	e, _ := wrappedGitEngine(t, "pack-objects", "\t\t\"$real\" \"$@\" || exit\n\t\texec sleep 60")
	const budget = 1500 * time.Millisecond
	e.compactBudget = budget
	var workspaces []domain.WorkspaceID
	loose := map[domain.WorkspaceID]int{}
	for i := range 3 {
		ws := domain.WorkspaceID(fmt.Sprintf("ws%d", i))
		seedEvidenceWorkspace(t, e, ws)
		repo, repoErr := e.repoPath(ws)
		if repoErr != nil {
			t.Fatal(repoErr)
		}
		writeLooseCommit(t, e, repo, "refs/heads/loose", "loose", compactLoose)
		workspaces, loose[ws] = append(workspaces, ws), looseObjects(t, e, repo)
	}
	stale := filepath.Join(e.cfg.ReposDir, compactScratch+"stale")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}

	began := time.Now()
	e.CompactWorkspaceRepos(t.Context(), workspaces)
	if took, bound := time.Since(began), budget+processGroupKillDelay; took > bound {
		t.Fatalf("the start's compaction took %v, want at most its %v budget and the kill delay, %v", took, budget, bound)
	}
	scratches, err := filepath.Glob(filepath.Join(e.cfg.ReposDir, compactScratch+"*"))
	if err != nil || len(scratches) != 0 {
		t.Fatalf("scratch directories after the compaction: %v (%v), want none", scratches, err)
	}
	if !exists(filepath.Join(e.cfg.ReposDir, compactStamp)) {
		t.Error("a compaction stopped by its budget wrote no stamp, so the next start would run it again")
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

// A start compacts at most once per compactInterval, by the stamp the
// last run wrote; a stale, unreadable or future stamp does not stop it.
func TestStartupCompactionRunsOncePerDay(t *testing.T) {
	e := newCompactEngine(t)
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	stamp := filepath.Join(e.cfg.ReposDir, compactStamp)
	// compacted reports whether a start packed any of the loose objects it
	// found, after adding compactLoose of them.
	round := 0
	compacted := func() bool {
		t.Helper()
		round++
		writeLooseCommit(t, e, repo, fmt.Sprintf("refs/heads/round-%d", round), fmt.Sprintf("round %d", round), compactLoose)
		before := looseObjects(t, e, repo)
		e.CompactWorkspaceRepos(t.Context(), []domain.WorkspaceID{"ws1"})
		return looseObjects(t, e, repo) < before
	}
	if !compacted() {
		t.Fatal("the first start did not compact")
	}
	if !exists(stamp) {
		t.Fatal("the first start wrote no stamp")
	}
	if compacted() {
		t.Fatal("a second start within a day compacted")
	}
	for _, content := range []string{
		time.Now().Add(-compactInterval - time.Minute).UTC().Format(time.RFC3339),
		"not a time",
		time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	} {
		if err = os.WriteFile(stamp, []byte(content+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if !compacted() {
			t.Fatalf("a start with the stamp %q did not compact", content)
		}
	}
}

// With time for one pack, the repository with the most loose objects
// gets it.
func TestStartupCompactionPacksTheLoosestRepositoryFirst(t *testing.T) {
	e, bin := wrappedGitEngine(t, "pack-objects", "\t\techo \"$2\" >> \"$(dirname \"$0\")/packed\"")
	order := filepath.Join(bin, "packed")
	counts := map[domain.WorkspaceID]int{"few": compactLoose, "many": 2 * compactLoose}
	for ws, n := range counts {
		seedEvidenceWorkspace(t, e, ws)
		repo, repoErr := e.repoPath(ws)
		if repoErr != nil {
			t.Fatal(repoErr)
		}
		writeLooseCommit(t, e, repo, "refs/heads/loose", string(ws), n)
	}
	e.CompactWorkspaceRepos(t.Context(), []domain.WorkspaceID{"few", "many"})
	got, err := os.ReadFile(order)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Fields(string(got)); len(lines) != 2 || !strings.HasSuffix(lines[0], "many.git") {
		t.Fatalf("pack-objects ran in %v, want many.git first", lines)
	}
}

// A batch takes at most compactBatchBytes of object content, so a pack of
// large objects still fits a start's budget; an object larger than a whole
// batch stays loose instead of stopping every start.
func TestStartupCompactionCapsABatchBySize(t *testing.T) {
	e := newCompactEngine(t)
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	writeLooseCommit(t, e, repo, "refs/heads/loose", "loose", compactLoose)
	// Random, so its loose file is as large as its content.
	content := make([]byte, 128<<10)
	if _, err = rand.Read(content); err != nil {
		t.Fatal(err)
	}
	huge, err := e.gitInput(t.Context(), repo, e.gitEnv(), content, "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	before := looseObjects(t, e, repo)
	e.compactBatchBytes = 64 << 10
	e.CompactWorkspaceRepos(t.Context(), []domain.WorkspaceID{"ws1"})
	after := looseObjects(t, e, repo)
	if after >= before || after <= 1 {
		t.Fatalf("loose objects %d before the compaction and %d after, want some but not all packed under a 64 KiB batch", before, after)
	}
	if !exists(filepath.Join(repo, "objects", huge[:2], huge[2:])) {
		t.Error("an object larger than a batch was packed")
	}
}

// The batch is capped by the objects' content, not their compressed loose
// files: a loose file of a few KiB can hold a large object that would not
// fit a start's budget.
func TestStartupCompactionCapsABatchByContentSize(t *testing.T) {
	e := newCompactEngine(t)
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	writeLooseCommit(t, e, repo, "refs/heads/loose", "loose", compactLoose)
	large, err := e.gitInput(t.Context(), repo, e.gitEnv(), make([]byte, 4<<20), "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(repo, "objects", large[:2], large[2:])
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	e.compactBatchBytes = 1 << 20
	if info.Size() >= e.compactBatchBytes {
		t.Fatalf("the loose file of 4 MiB of zeros takes %d bytes, want it under the 1 MiB batch", info.Size())
	}
	e.CompactWorkspaceRepos(t.Context(), []domain.WorkspaceID{"ws1"})
	if !exists(file) {
		t.Error("a 4 MiB object in a small loose file was packed under a 1 MiB batch")
	}
}

// A loose file with more than one link keeps its name in the repository.
func TestStartupCompactionKeepsAHardlinkedLooseFile(t *testing.T) {
	e := newCompactEngine(t)
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	commit := writeLooseCommit(t, e, repo, "refs/heads/loose", "loose", compactLoose)
	file := filepath.Join(repo, "objects", commit[:2], commit[2:])
	if err = os.Link(file, filepath.Join(filepath.Dir(repo), "other-link")); err != nil {
		t.Fatal(err)
	}
	e.CompactWorkspaceRepos(t.Context(), []domain.WorkspaceID{"ws1"})
	if !exists(file) {
		t.Fatal("the repository's name of a hard-linked loose object was deleted")
	}
	if n := looseObjects(t, e, repo); n != 1 {
		t.Fatalf("%d loose objects after the compaction, want only the hard-linked one", n)
	}
	if out, catErr := e.git(t.Context(), repo, "cat-file", "-t", commit); catErr != nil || out != "commit" {
		t.Fatalf("the hard-linked object reads as %q (%v)", out, catErr)
	}
}

// A loose file whose content hashes to another id is packed under that
// other id, so its own id is not in the pack and its file stays.
func TestStartupCompactionKeepsALooseFileItsPackDoesNotHold(t *testing.T) {
	e := newCompactEngine(t)
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	writeLooseCommit(t, e, repo, "refs/heads/loose", "loose", compactLoose)
	real, err := e.gitInput(t.Context(), repo, e.gitEnv(), []byte("restored under the wrong name\n"), "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	wrong := real[:39] + string("0123456789abcdef"[(strings.IndexByte("0123456789abcdef", real[39])+1)%16])
	from, to := filepath.Join(repo, "objects", real[:2], real[2:]), filepath.Join(repo, "objects", wrong[:2], wrong[2:])
	if err = os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	e.CompactWorkspaceRepos(t.Context(), []domain.WorkspaceID{"ws1"})
	if !exists(to) {
		t.Fatalf("the loose file of %s, whose content is %s, was deleted though the pack holds only %s", wrong, real, real)
	}
	if n := looseObjects(t, e, repo); n != 1 {
		t.Fatalf("%d loose objects after the compaction, want only the misnamed one", n)
	}
}

// A start stopped between moving a pack in and moving its index in leaves
// a pack git ignores. The next start removes it, also within the day of
// the stamp, and leaves a pack whose index did follow.
func TestStartupCompactionRemovesAPackLeftWithoutItsIndex(t *testing.T) {
	e := newCompactEngine(t)
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	stamp := filepath.Join(e.cfg.ReposDir, compactStamp)
	if err = os.WriteFile(stamp, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	packs := filepath.Join(repo, "objects", "pack")
	if err = os.MkdirAll(packs, 0o755); err != nil {
		t.Fatal(err)
	}
	left := filepath.Join(packs, "pack-"+strings.Repeat("a", 40))
	kept := filepath.Join(packs, "pack-"+strings.Repeat("b", 40))
	for _, file := range []string{left + ".pack", left + ".rev", kept + ".pack", kept + ".idx"} {
		if err = os.WriteFile(file, []byte("pack\n"), 0o444); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{"left": left, "kept": kept} {
		scratch := filepath.Join(e.cfg.ReposDir, compactScratch+name)
		if err = os.MkdirAll(scratch, 0o700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(scratch, compactInstalling), []byte(target+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.CompactWorkspaceRepos(t.Context(), []domain.WorkspaceID{"ws1"})
	for _, file := range []string{left + ".pack", left + ".rev"} {
		if exists(file) {
			t.Errorf("%s, moved in without its index, is still there", filepath.Base(file))
		}
	}
	for _, file := range []string{kept + ".pack", kept + ".idx"} {
		if !exists(file) {
			t.Errorf("%s, whose index was in place, was removed", filepath.Base(file))
		}
	}
	if scratches, globErr := filepath.Glob(filepath.Join(e.cfg.ReposDir, compactScratch+"*")); globErr != nil || len(scratches) != 0 {
		t.Errorf("scratch after the start: %v (%v)", scratches, globErr)
	}
}

// Deleting loose copies stops at the deadline between chunks; the packed
// objects' loose copies left behind are harmless.
func TestUnlinkPackedStopsAtItsDeadline(t *testing.T) {
	e := newCompactEngine(t)
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	writeLooseCommit(t, e, repo, "refs/heads/loose", "loose", 2*compactUnlinkChunk)
	ids, err := e.looseBatch(t.Context(), repo, compactBatch, compactBatchBytes)
	if err != nil {
		t.Fatal(err)
	}
	packed := map[string]bool{}
	for _, id := range ids {
		packed[id] = true
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	before := looseObjects(t, e, repo)
	if err = unlinkPacked(ctx, repo, ids, packed); !errors.Is(err, context.Canceled) {
		t.Fatalf("unlinkPacked after its deadline = %v, want context.Canceled", err)
	}
	if n := looseObjects(t, e, repo); n != before {
		t.Fatalf("unlinkPacked after its deadline deleted %d loose files", before-n)
	}
}

// index-pack runs in its own process group, so the budget stops it and
// everything it started.
func TestStartupCompactionStopsIndexPackAtItsBudget(t *testing.T) {
	e, _ := wrappedGitEngine(t, "index-pack", "\t\tsleep 60")
	const budget = 1500 * time.Millisecond
	e.compactBudget = budget
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	writeLooseCommit(t, e, repo, "refs/heads/loose", "loose", compactLoose)
	began := time.Now()
	e.CompactWorkspaceRepos(t.Context(), []domain.WorkspaceID{"ws1"})
	if took, bound := time.Since(began), budget+processGroupKillDelay; took > bound {
		t.Fatalf("the start's compaction took %v with index-pack hung, want at most its %v budget and the kill delay, %v", took, budget, bound)
	}
}

// The stamp is written before anything is packed, so a start stopped
// during the run does not run it again the same day.
func TestStartupCompactionStampsBeforeItPacks(t *testing.T) {
	e, bin := wrappedGitEngine(t, "pack-objects", "\t\t[ -e \"$(dirname \"$2\")/"+compactStamp+"\" ] && : > \"$(dirname \"$0\")/stamped\"")
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	writeLooseCommit(t, e, repo, "refs/heads/loose", "loose", compactLoose)
	e.CompactWorkspaceRepos(t.Context(), []domain.WorkspaceID{"ws1"})
	if !exists(filepath.Join(bin, "stamped")) {
		t.Fatal("pack-objects ran before the stamp was written")
	}
}

// With a relative data directory the scratch paths given to git, which
// runs in the repository, are absolute.
func TestStartupCompactionWithARelativeDataDir(t *testing.T) {
	t.Chdir(t.TempDir())
	e, err := newConfiguredEngine(Config{ReposDir: filepath.Join("data", "repos"), CheckoutsDir: filepath.Join("data", "checkouts")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	repo, err := e.InitWorkspaceRepo(t.Context(), "ws1")
	if err != nil {
		t.Fatal(err)
	}
	writeLooseCommit(t, e, repo, "refs/heads/loose", "loose", compactLoose)
	e.CompactWorkspaceRepos(t.Context(), []domain.WorkspaceID{"ws1"})
	if n := looseObjects(t, e, repo); n != 0 {
		t.Fatalf("%d loose objects after a compaction with a relative data directory, want 0", n)
	}
}

// A compaction keeps loose files with more than one link, so it neither
// counts nor packs them: a workspace whose loose files all have another
// link gets no pack, and one with a mix gets a pack of the others only.
func TestStartupCompactionLeavesLooseFilesWithOtherLinks(t *testing.T) {
	e := newCompactEngine(t)
	seedEvidenceWorkspace(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	writeLooseCommit(t, e, repo, "refs/heads/linked", "linked", compactLoose)
	if _, _, err = e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "links", ""); err != nil {
		t.Fatal(err)
	}
	packs := func() int {
		matches, globErr := filepath.Glob(filepath.Join(repo, "objects", "pack", "*.pack"))
		if globErr != nil {
			t.Fatal(globErr)
		}
		return len(matches)
	}
	// The checkout's owned marker leaves one loose file with no other link.
	unlinked, err := countLooseObjects(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	loose, before := looseObjects(t, e, repo), packs()
	linked := loose - unlinked
	e.CompactWorkspaceRepos(t.Context(), []domain.WorkspaceID{"ws1"})
	if n, made := looseObjects(t, e, repo), packs()-before; n != loose || made != 0 {
		t.Fatalf("a compaction of %d loose files, %d with other links, left %d loose and made %d packs, want them all left and no pack", loose, linked, n, made)
	}

	if err = os.Remove(filepath.Join(e.cfg.ReposDir, compactStamp)); err != nil {
		t.Fatal(err)
	}
	writeLooseCommit(t, e, repo, "refs/heads/unlinked", "unlinked", compactLoose)
	e.CompactWorkspaceRepos(t.Context(), []domain.WorkspaceID{"ws1"})
	if n, made := looseObjects(t, e, repo), packs()-before; n != linked || made != 1 {
		t.Fatalf("a compaction of %d linked and %d unlinked loose files left %d loose and made %d packs, want the %d linked left and one pack",
			linked, compactLoose, n, made, linked)
	}
}

func TestCompactionCleansOnlyTheLiteralDataDirectory(t *testing.T) {
	root := t.TempDir()
	repos := filepath.Join(root, "data[1]")
	stale := filepath.Join(repos, compactScratch+"old")
	other := filepath.Join(root, "data1", compactScratch+"old")
	for _, path := range []string{stale, other} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	e := &Engine{cfg: Config{ReposDir: repos}}
	e.CompactWorkspaceRepos(t.Context(), nil)
	if _, err := os.Stat(other); err != nil {
		t.Errorf("unrelated scratch: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale scratch: %v", err)
	}
}
