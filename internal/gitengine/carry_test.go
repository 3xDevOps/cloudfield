package gitengine

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// carriedSession is a session of ws1 whose checkout holds every kind of git
// work a carry takes, and what each was when the session left it.
type carriedSession struct {
	e                              *Engine
	repo, checkout, branch         string
	base                           string
	stashOld, stashNew             string
	light, annotated, note, custom string
	side, worktree                 string
}

func newCarriedSession(t *testing.T) carriedSession {
	t.Helper()
	s := newCarriedWorktree(t)
	if s.e.view == nil {
		// Only the head is carried when the folder is outside the checkout.
		runCheckoutGit(t, s.checkout, "worktree", "move", "wt", filepath.Join(t.TempDir(), "wt"))
	}
	return s
}

func carryEngine(t *testing.T) (*Engine, string) {
	t.Helper()
	e := newUnitEngine(t)
	if _, err := e.InitWorkspaceRepo(t.Context(), "ws1"); err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	return e, repo
}

func newCarriedWorktree(t *testing.T) carriedSession {
	t.Helper()
	e, repo := carryEngine(t)
	e.cfg.CarryGitWork = true
	agent := strings.Fields(testAuthor)
	git := func(dir string, args ...string) string {
		t.Helper()
		return runCheckoutGit(t, dir, append(agent, args...)...)
	}
	checkout, branch, err := e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	s := carriedSession{e: e, repo: repo, checkout: checkout, branch: branch, base: git(checkout, "rev-parse", "HEAD")}
	commitRandom(t, checkout, "work", 64)
	for _, name := range []string{"older", "newer"} {
		if err = os.WriteFile(filepath.Join(checkout, "work"), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		git(checkout, "stash", "push", "--quiet", "-m", name)
	}
	s.stashOld, s.stashNew = git(checkout, "rev-parse", "stash@{1}"), git(checkout, "rev-parse", "stash@{0}")
	git(checkout, "tag", "light")
	git(checkout, "tag", "-a", "-m", "annotated", "annotated")
	git(checkout, "notes", "add", "-m", "a note", "HEAD")
	git(checkout, "update-ref", "refs/custom/thing", s.base)
	s.light, s.annotated = git(checkout, "rev-parse", "refs/tags/light"), git(checkout, "rev-parse", "refs/tags/annotated")
	s.note, s.custom = git(checkout, "rev-parse", "refs/notes/commits"), s.base
	git(checkout, "worktree", "add", "--quiet", "-b", "in-worktree", "wt", s.base)
	s.worktree = commitRandom(t, filepath.Join(checkout, "wt"), "in-worktree", 64)
	git(checkout, "branch", "side", s.base)
	git(checkout, "switch", "--quiet", "side")
	s.side = commitRandom(t, checkout, "side", 64)
	git(checkout, "switch", "--quiet", branch)
	// A rebase a commit of the files does not end.
	rebase := filepath.Join(checkout, ".git", "rebase-merge")
	if err = os.Mkdir(rebase, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]string{"orig-head": s.side, "onto": s.base} {
		if err = os.WriteFile(filepath.Join(rebase, name), []byte(id+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// reopen builds the session's next checkout, as a start after a release
// does.
func (s carriedSession) reopen(t *testing.T) string {
	t.Helper()
	run := domain.Run{ID: "run1", WorkspaceID: "ws1", Branch: s.branch, BaseBranch: "main", BaseCommit: s.base}
	got, err := s.e.ReopenRunCheckout(t.Context(), &run, nil, false, false, "")
	if err != nil {
		t.Fatalf("ReopenRunCheckout: %v", err)
	}
	return got[0].Path
}

// carriedRefs are the refs a restore left under carriedRoot in checkout, by
// their names below the carry's own folder.
func carriedRefs(t *testing.T, checkout string) map[string]string {
	t.Helper()
	refs := map[string]string{}
	for line := range strings.SplitSeq(runCheckoutGit(t, checkout, "for-each-ref", "--format=%(objectname) %(refname)", carriedRoot), "\n") {
		id, ref, _ := strings.Cut(line, " ")
		if _, name, ok := strings.Cut(strings.TrimPrefix(ref, carriedRoot), "/"); ok {
			refs[name] = id
		}
	}
	return refs
}

func TestCarriedGitWorkReturnsAfterEveryWorkspaceBranchIsDeleted(t *testing.T) {
	s := newCarriedSession(t)
	ctx := t.Context()
	const packedCopy = "refs/cloudfield/copies/side/tags/v1"
	runCheckoutGit(t, s.checkout, "update-ref", packedCopy, s.annotated)
	runCheckoutGit(t, s.checkout, "pack-refs", "--all")
	const copyRef = "refs/cloudfield/copies/side/stash/0"
	runCheckoutGit(t, s.checkout, "update-ref", copyRef, s.stashOld)
	runCheckoutGit(t, s.checkout, "update-ref", carryPins+"private/0", s.base)
	// More of the workspace's remote-tracking refs than one listing reads.
	fetched := filepath.Join(s.checkout, ".git", "refs", "remotes", "origin", "fetched")
	if err := os.MkdirAll(fetched, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range maxUncarriedRefs + 1 {
		if err := os.WriteFile(filepath.Join(fetched, strconv.Itoa(i)), []byte(s.base+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := endCheckout(t, s.e, ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.checkout); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the checkout was kept though its git work was carried: %v", err)
	}
	last := runCheckoutGit(t, s.repo, "rev-parse", s.branch)
	for name, id := range map[string]string{"stash": s.stashNew, "tag": s.annotated, "note": s.note, "worktree": s.worktree, "side": s.side} {
		if s.e.hasObject(ctx, s.repo, id) {
			t.Fatalf("the workspace repository holds the carried %s %s", name, id)
		}
	}
	for ref := range strings.SplitSeq(runCheckoutGit(t, s.repo, "for-each-ref", "--format=%(refname)", "refs/heads/", "refs/tags/"), "\n") {
		runCheckoutGit(t, s.repo, "update-ref", "-d", ref)
	}
	runCheckoutGit(t, s.repo, "reflog", "expire", "--expire=now", "--all")
	runCheckoutGit(t, s.repo, "gc", "--quiet", "--prune=now")
	if s.e.hasObject(ctx, s.repo, s.stashNew) || s.e.hasObject(ctx, s.repo, last) {
		t.Fatal("the workspace repository still holds what its branches held")
	}

	next := s.reopen(t)
	want := map[string]string{
		"refs/tags/light":              s.light,
		"refs/tags/annotated":          s.annotated,
		"refs/notes/commits":           s.note,
		"refs/custom/thing":            s.custom,
		copyRef:                        s.stashOld,
		packedCopy:                     s.annotated,
		"refs/heads/side":              s.side,
		"refs/heads/in-worktree":       s.worktree,
		"stash@{0}":                    s.stashNew,
		"stash@{1}":                    s.stashOld,
		"refs/tags/annotated^{commit}": s.light,
		"refs/heads/" + s.branch:       s.base,
	}
	for name, id := range want {
		if got := runCheckoutGit(t, next, "rev-parse", "--verify", name); got != id {
			t.Errorf("%s = %s, want %s", name, got, id)
		}
	}
	wantCarried := map[string]string{
		"HEAD":                                last,
		"worktrees/wt":                        s.worktree,
		"operations/0/rebase-merge/orig-head": s.side,
		"operations/1/rebase-merge/onto":      s.base,
	}
	carried := carriedRefs(t, next)
	// TestWhatWasStagedBeforeTheFinalCommitIsCarried covers the staging.
	delete(carried, "staged")
	if !maps.Equal(carried, wantCarried) {
		t.Errorf("refs under %s = %v, want %v", carriedRoot, carried, wantCarried)
	}
	if got := runCheckoutGit(t, next, "stash", "list", "--format=%gs"); got != "On "+s.branch+": newer\nOn "+s.branch+": older" {
		t.Errorf("stash list = %q, want newer then older", got)
	}
	if got := runCheckoutGit(t, next, "for-each-ref", "--format=%(refname)", carryPins); got != "" {
		t.Errorf("the checkout keeps the archive's pins: %s", got)
	}
	runCheckoutGit(t, next, "fsck", "--connectivity-only", "--no-dangling")
}

func TestACarryThatCannotBeProvenKeepsTheCheckout(t *testing.T) {
	s := newCarriedSession(t)
	if err := os.MkdirAll(filepath.Join(s.checkout, ".git", "refs", "custom", "sp ace"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.checkout, ".git", "refs", "custom", "sp ace", "ref"), []byte(s.base+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := endCheckout(t, s.e, t.Context())
	if err == nil || !strings.Contains(err.Error(), "cannot be carried") {
		t.Fatalf("cleanup = %v, want the checkout kept for a name that cannot be carried", err)
	}
	if out := runCheckoutGit(t, s.checkout, "stash", "list"); strings.Count(out, "\n") != 1 {
		t.Fatalf("the kept checkout's stashes = %q", out)
	}
}

func TestACarryIsTakenAgainFromTheNextCheckoutAndForgottenWithItsWork(t *testing.T) {
	s := newCarriedSession(t)
	ctx := t.Context()
	if err := endCheckout(t, s.e, ctx); err != nil {
		t.Fatal(err)
	}
	first := carriedRefs(t, s.reopen(t))
	if err := endCheckout(t, s.e, ctx); err != nil {
		t.Fatal(err)
	}
	next := s.reopen(t)
	if got := runCheckoutGit(t, next, "rev-parse", "stash@{0}", "stash@{1}", "refs/tags/annotated"); got != s.stashNew+"\n"+s.stashOld+"\n"+s.annotated {
		t.Fatalf("the second checkout's stashes and tag = %q", got)
	}
	if got := runCheckoutGit(t, next, "stash", "list", "--format=%H"); got != s.stashNew+"\n"+s.stashOld {
		t.Fatalf("the second checkout's stash list = %q", got)
	}
	second := carriedRefs(t, next)
	for name, id := range first {
		if second[name] != id {
			t.Errorf("the second checkout has %s at %q, want %s as the first left it", name, second[name], id)
		}
	}
	for ref := range strings.SplitSeq(runCheckoutGit(t, next, "for-each-ref", "--format=%(refname)", "refs/stash", "refs/tags/", "refs/notes/", "refs/custom/", "refs/carried/", "refs/heads/side", "refs/heads/in-worktree"), "\n") {
		runCheckoutGit(t, next, "update-ref", "-d", ref)
	}
	if err := endCheckout(t, s.e, ctx); err != nil {
		t.Fatal(err)
	}
	if out := runCheckoutGit(t, s.reopen(t), "for-each-ref", "--format=%(refname)", "refs/stash", "refs/tags/", "refs/custom/", "refs/carried/"); out != "" {
		t.Fatalf("a later checkout got back git work the session removed: %s", out)
	}
}

func TestACheckoutIsNotBuiltOverACarryItsArchiveLost(t *testing.T) {
	for name, lose := range map[string]func(t *testing.T, archive string){
		"a pin": func(t *testing.T, archive string) {
			pin := strings.SplitN(runCheckoutGit(t, archive, "for-each-ref", "--format=%(refname)", carryPins), "\n", 2)[0]
			runCheckoutGit(t, archive, "update-ref", "-d", pin)
		},
		"its objects": func(t *testing.T, archive string) {
			packs, err := filepath.Glob(filepath.Join(archive, "objects", "pack", "*"))
			if err != nil || len(packs) == 0 {
				t.Fatalf("the archive's packs = %v, %v", packs, err)
			}
			for _, pack := range packs {
				if err = os.Remove(pack); err != nil {
					t.Fatal(err)
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newCarriedSession(t)
			if err := endCheckout(t, s.e, t.Context()); err != nil {
				t.Fatal(err)
			}
			lose(t, savedRepo(s.repo, "run1"))
			run := domain.Run{ID: "run1", WorkspaceID: "ws1", Branch: s.branch, BaseBranch: "main", BaseCommit: s.base}
			if _, err := s.e.ReopenRunCheckout(t.Context(), &run, nil, false, false, ""); err == nil || !strings.Contains(err.Error(), "verify the carry") {
				t.Fatalf("ReopenRunCheckout = %v, want the carry refused", err)
			}
			if _, err := os.Stat(s.checkout); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("a refused reopen left a checkout: %v", err)
			}
		})
	}
}

func TestWithCarryOffACheckoutWithAStashIsKept(t *testing.T) {
	s := newCarriedSession(t)
	s.e.cfg.CarryGitWork = false
	if err := endCheckout(t, s.e, t.Context()); err == nil || !strings.Contains(err.Error(), "a stash") {
		t.Fatalf("cleanup = %v, want the checkout kept for its stash", err)
	}
	if _, err := os.Stat(filepath.Join(savedRepo(s.repo, "run1"), "carry")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a carry was taken with the setting off: %v", err)
	}
}

// What a session had staged when the server committed its files is in its
// next checkout, for git read-tree to stage again: when it was not what
// HEAD held, when it was and the files had moved on, and when the files
// were back at HEAD so that the commit had nothing to make.
func TestWhatWasStagedBeforeTheFinalCommitIsCarried(t *testing.T) {
	for name, files := range map[string][2]string{
		"staged and files both changed":      {"staged\n", "left unstaged\n"},
		"staged is HEAD, the files changed":  {"", "left unstaged\n"},
		"staged changed, the files are HEAD": {"staged\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			s := newCarriedSession(t)
			work := filepath.Join(s.checkout, "work")
			committed, err := os.ReadFile(work)
			if err != nil {
				t.Fatal(err)
			}
			write := func(content string) {
				t.Helper()
				data := []byte(content)
				if content == "" {
					data = committed
				}
				if writeErr := os.WriteFile(work, data, 0o644); writeErr != nil {
					t.Fatal(writeErr)
				}
			}
			write(files[0])
			runCheckoutGit(t, s.checkout, "add", "work")
			staged := runCheckoutGit(t, s.checkout, "write-tree")
			write(files[1])
			if err = endCheckout(t, s.e, t.Context()); err != nil {
				t.Fatalf("cleanup = %v, want the checkout gone", err)
			}
			next := s.reopen(t)
			if got := carriedRefs(t, next)["staged"]; got != staged {
				t.Fatalf("the carried staged tree = %q, want %s", got, staged)
			}
			runCheckoutGit(t, next, "read-tree", staged)
			if got := runCheckoutGit(t, next, "write-tree"); got != staged {
				t.Fatalf("the index read back = %s, want %s", got, staged)
			}
		})
	}
}

func mergeConflict(t *testing.T, dir, branch string) string {
	t.Helper()
	merge := exec.Command("git", append(strings.Fields(testAuthor), "merge", "--no-edit", branch)...)
	merge.Dir = dir
	merge.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := merge.CombinedOutput()
	unmerged := runCheckoutGit(t, dir, "ls-files", "--unmerged")
	if err == nil || unmerged == "" {
		t.Fatalf("expected conflicts merging %s: %v\n%s", branch, err, out)
	}
	return unmerged
}

// Staging git cannot write as a tree, as in a merge with conflicts, is not
// committed over: the commit is refused and the checkout stays as it is.
func TestACommitThatWouldLoseConflictedStagingIsRefused(t *testing.T) {
	s := newCarriedWorktree(t)
	commitRandom(t, filepath.Join(s.checkout, "wt"), "work", 64)
	unmerged := mergeConflict(t, s.checkout, "in-worktree")
	_, err := s.e.CommitAll(t.Context(), "run1", "wip: a task", domain.GitIdentity{Name: "Member", Email: "member@example.com"}, nil)
	if err == nil || !strings.Contains(err.Error(), ErrStagingUnkept.Error()) {
		t.Fatalf("CommitAll = %v, want it refused for the staging", err)
	}
	if got := runCheckoutGit(t, s.checkout, "ls-files", "--unmerged"); got != unmerged {
		t.Fatalf("the index changed under a refused commit: %q", got)
	}
	if err = endCheckout(t, s.e, t.Context()); !errors.Is(err, ErrCheckoutKept) {
		t.Fatalf("cleanup = %v, want the checkout kept", err)
	}
}

// A linked worktree's uncommitted files leave as one unsigned commit on its
// head, beside what it had staged, and no longer keep the checkout.
func TestALinkedWorktreesUncommittedFilesAreCarriedAsACommit(t *testing.T) {
	s := newCarriedWorktree(t)
	wt := filepath.Join(s.checkout, "wt")
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(wt, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("in-worktree", "staged\n")
	runCheckoutGit(t, wt, "add", "in-worktree")
	staged := runCheckoutGit(t, wt, "write-tree")
	write("in-worktree", "left unstaged\n")
	write("untracked", "new\n")
	if s.e.view == nil {
		proveWorktreeKept(t, s)
		return
	}
	if err := endCheckout(t, s.e, t.Context()); err != nil {
		t.Fatalf("cleanup = %v, want the checkout gone", err)
	}
	next := s.reopen(t)
	carried := carriedRefs(t, next)
	commit := carried["worktrees/wt"]
	if commit == "" || commit == s.worktree {
		t.Fatalf("the carried worktree head = %q, want a commit on %s", commit, s.worktree)
	}
	if got := runCheckoutGit(t, next, "rev-parse", commit+"^"); got != s.worktree {
		t.Fatalf("the commit's parent = %s, want the worktree's head %s", got, s.worktree)
	}
	for name, want := range map[string]string{"in-worktree": "left unstaged", "untracked": "new"} {
		if got := runCheckoutGit(t, next, "show", commit+":"+name); got != want {
			t.Errorf("%s in the commit = %q, want %q", name, got, want)
		}
	}
	if got := runCheckoutGit(t, next, "show", "-s", "--format=%G?", commit); got != "N" {
		t.Errorf("the commit's signature state = %q, want none", got)
	}
	if got := carried["worktree-staged/wt"]; got != staged {
		t.Errorf("the worktree's carried staging = %q, want %s", got, staged)
	}
}

// A linked worktree whose staging git cannot write as a tree keeps the
// checkout: nothing is carried for a checkout the check could not list.
func TestALinkedWorktreeWithConflictedStagingKeepsTheCheckout(t *testing.T) {
	s := newCarriedWorktree(t)
	wt := filepath.Join(s.checkout, "wt")
	runCheckoutGit(t, s.checkout, "branch", "theirs", s.base)
	other := filepath.Join(s.checkout, "other")
	runCheckoutGit(t, s.checkout, "worktree", "add", "--quiet", other, "theirs")
	commitRandom(t, other, "in-worktree", 64)
	mergeConflict(t, wt, "theirs")
	if s.e.view == nil {
		proveWorktreeKept(t, s)
		return
	}
	carries, err := s.e.CheckAndCarry(t.Context(), "run1")
	if err == nil || !strings.Contains(err.Error(), ErrStagingUnkept.Error()) || len(carries) != 0 {
		t.Fatalf("CheckAndCarry = %v, %v, want no carry and the staging named", carries, err)
	}
	if err = s.e.RemoveRunCheckout(t.Context(), "run1"); !errors.Is(err, ErrCheckoutKept) {
		t.Fatalf("cleanup = %v, want the checkout kept", err)
	}
}

func proveWorktreeKept(t *testing.T, s carriedSession) {
	t.Helper()
	carries, err := s.e.CheckAndCarry(t.Context(), "run1")
	if err == nil || !strings.Contains(err.Error(), "requires git-view") || len(carries) != 0 {
		t.Fatalf("CheckAndCarry = %v, %v, want the checkout kept without a view", carries, err)
	}
	if err = s.e.RemoveRunCheckout(t.Context(), "run1"); !errors.Is(err, ErrCheckoutKept) {
		t.Fatalf("cleanup = %v, want the checkout kept", err)
	}
}

func TestOnlyTheCurrentCarryLastsUntilSessionDeletion(t *testing.T) {
	s := newCarriedSession(t)
	ctx := t.Context()
	carry := func() string {
		t.Helper()
		got, err := s.e.CheckAndCarry(ctx, "run1")
		if err != nil || len(got) != 1 || got[0].Carry == nil {
			t.Fatalf("CheckAndCarry = %v, %v", got, err)
		}
		return got[0].Carry.Digest
	}
	first := carry()
	runCheckoutGit(t, s.checkout, "tag", "another")
	second := carry()
	archive := savedRepo(s.repo, "run1")
	dir := carryDir(archive, "run1")
	pins := func() string { return runCheckoutGit(t, archive, "for-each-ref", "--format=%(refname)", carryPins) }
	if refs := pins(); !strings.Contains(refs, second) || strings.Contains(refs, first) {
		t.Fatalf("pins after the second carry: %s", refs)
	}
	if _, err := os.Stat(filepath.Join(dir, first+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("superseded manifest: %v", err)
	}
	if err := s.e.RemoveRunHistory(ctx, "run1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) || pins() != "" {
		t.Fatalf("carry after deletion: %v, %s", err, pins())
	}
}

func TestCarriedWorkFollowsTheWorkspaceRepository(t *testing.T) {
	s := newCarriedSession(t)
	if err := endCheckout(t, s.e, t.Context()); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "repos")
	if err := os.Rename(s.e.cfg.ReposDir, restored); err != nil {
		t.Fatal(err)
	}
	s.e.cfg.ReposDir = restored
	checkout := s.reopen(t)
	for ref, want := range map[string]string{"stash@{0}": s.stashNew, "stash@{1}": s.stashOld, "refs/tags/annotated": s.annotated, "refs/custom/thing": s.base} {
		if got := runCheckoutGit(t, checkout, "rev-parse", ref); got != want {
			t.Errorf("%s after moving the repository = %s, want %s", ref, got, want)
		}
	}
}
