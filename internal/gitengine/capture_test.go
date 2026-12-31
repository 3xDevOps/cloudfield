package gitengine

import (
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

var captureAuthor = domain.GitIdentity{Name: "Member", Email: "member@example.com"}

func capturedRun(s carriedSession) *domain.Run {
	return &domain.Run{ID: "run1", WorkspaceID: "ws1", Branch: s.branch, BaseBranch: "main", BaseCommit: s.base, VMGeneration: 3}
}

func captureAt(run *domain.Run, wake uint64) artifact.Capture {
	return artifact.Capture{Run: run.ID, Generation: run.VMGeneration, Wake: wake, At: time.Unix(1_700_000_000, 0), Clean: true}
}

// checkoutGitState is what a capture must leave as it found it: HEAD, every
// ref and the index, byte for byte.
func checkoutGitState(t *testing.T, checkout string) string {
	t.Helper()
	index, err := os.ReadFile(filepath.Join(checkout, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	head, err := os.ReadFile(filepath.Join(checkout, ".git", "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(index)
	return string(head) + runCheckoutGit(t, checkout, "for-each-ref", "--format=%(objectname) %(refname)") + "\n" + string(sum[:])
}

func mustCapture(t *testing.T, e *Engine, run *domain.Run, wake uint64) []artifact.Receipt {
	t.Helper()
	receipts, err := e.CaptureWork(t.Context(), run, captureAt(run, wake))
	if err != nil {
		t.Fatalf("CaptureWork: %v", err)
	}
	return receipts
}

func mustPublish(t *testing.T, e *Engine, run *domain.Run, receipts []artifact.Receipt) string {
	t.Helper()
	commit, err := e.PublishCaptured(t.Context(), run, receipts, "wip: a task", captureAuthor, nil)
	if err != nil {
		t.Fatalf("PublishCaptured: %v", err)
	}
	return commit
}

// A capture of a checkout with uncommitted files writes nothing in the
// checkout or on a workspace branch, proves a tree and a carry, and the
// release builds the commit from them with the checkout gone.
func TestACaptureLeavesTheCheckoutAsItWasAndReleasesWithoutIt(t *testing.T) {
	s := newProofSession(t)
	ctx, run := t.Context(), capturedRun(s)
	leaveUncommitted(t, s.checkout)
	head := runCheckoutGit(t, s.checkout, "rev-parse", "HEAD")
	before := checkoutGitState(t, s.checkout)

	receipts := mustCapture(t, s.e, run, 2)
	if got := checkoutGitState(t, s.checkout); got != before {
		t.Fatalf("the capture changed the checkout's HEAD, refs or index:\n%q\nwas\n%q", got, before)
	}
	if tip := runCheckoutGit(t, s.repo, "rev-parse", "refs/heads/"+s.branch); tip != s.base {
		t.Fatalf("the capture moved the workspace branch to %s", tip)
	}
	if held := runCheckoutGit(t, s.repo, "for-each-ref", "--format=%(refname)", "refs/heads/", "refs/tags/"); strings.Contains(held, "carr") || strings.Contains(held, "capture") {
		t.Fatalf("the workspace repository names captured work: %s", held)
	}
	if len(receipts) != 2 || receipts[0].Kind != "tree" || receipts[1].Kind != "carry" || receipts[0].Size <= 0 || receipts[1].Size <= 0 {
		t.Fatalf("receipts = %+v, want one tree and one carry", receipts)
	}
	if err := artifact.VerifyDelete(run.ID, run.VMGeneration, 2, artifact.Digest{}, []domain.RunID{run.ID}, receipts); err != nil {
		t.Fatalf("the proofs do not cover the checkout: %v", err)
	}
	if again := mustCapture(t, s.e, run, 2); again[0].Manifest != receipts[0].Manifest || again[1].Manifest != receipts[1].Manifest {
		t.Fatalf("a second capture of the same sandbox names other manifests: %+v", again)
	}

	commit := mustPublish(t, s.e, run, receipts)
	if got := checkoutGitState(t, s.checkout); got != before {
		t.Fatal("the release changed the checkout's HEAD, refs or index")
	}
	if tip := runCheckoutGit(t, s.repo, "rev-parse", "refs/heads/"+s.branch); tip != commit {
		t.Fatalf("the branch is at %s, want the released commit %s", tip, commit)
	}
	if got := runCheckoutGit(t, s.repo, "log", "-1", "--format=%P|%an <%ae>|%s", commit); got != head+"|Member <member@example.com>|wip: a task" {
		t.Fatalf("the released commit = %q", got)
	}
	for file, want := range map[string]string{"work": "edited", "staged.txt": "v2", "untracked.txt": "new"} {
		if got := runCheckoutGit(t, s.repo, "show", commit+":"+file); got != want {
			t.Fatalf("%s in the released commit = %q, want %q", file, got, want)
		}
	}
	if again := mustPublish(t, s.e, run, receipts); again != commit {
		t.Fatalf("a second release made %s, want %s again", again, commit)
	}
	if err := s.e.DiscardRunCheckout(ctx, run.ID); err != nil {
		t.Fatal(err)
	}

	next := s.reopen(t)
	if got := runCheckoutGit(t, next, "rev-parse", "HEAD"); got != commit {
		t.Fatalf("the next checkout is at %s, want %s", got, commit)
	}
	carried := carriedRefs(t, next)
	if carried["staged"] == "" || carried["HEAD"] != "" {
		t.Fatalf("carried refs = %v, want the old staging alone", carried)
	}
	if got := runCheckoutGit(t, next, "show", carried["staged"]+":staged.txt"); got != "v1" {
		t.Fatalf("the old staging holds %q, want v1", got)
	}
}

func TestACleanCheckoutIsCapturedAndReleasedAtItsHead(t *testing.T) {
	s := newProofSession(t)
	run := capturedRun(s)
	head := runCheckoutGit(t, s.checkout, "rev-parse", "HEAD")
	receipts := mustCapture(t, s.e, run, 1)
	if err := artifact.VerifyDelete(run.ID, run.VMGeneration, 1, artifact.Digest{}, []domain.RunID{run.ID}, receipts); err != nil {
		t.Fatalf("the proofs do not cover the checkout: %v", err)
	}
	if commit := mustPublish(t, s.e, run, receipts); commit != head {
		t.Fatalf("the release of a clean checkout made %s, want its HEAD %s", commit, head)
	}
	if tip := runCheckoutGit(t, s.repo, "rev-parse", "refs/heads/"+s.branch); tip != head {
		t.Fatalf("the branch is at %s, want %s", tip, head)
	}
}

// A branch a member moved elsewhere is not written: the released commit
// stays in the private archive and returns as the next checkout's carried
// HEAD.
func TestAMovedBranchKeepsItsTipAndTheReleasedCommitIsHeld(t *testing.T) {
	s := newProofSession(t)
	ctx, run := t.Context(), capturedRun(s)
	leaveUncommitted(t, s.checkout)
	receipts := mustCapture(t, s.e, run, 2)
	elsewhere := runCheckoutGit(t, s.repo, append(strings.Fields(testAuthor), "commit-tree", s.base+"^{tree}", "-p", s.base, "-m", "elsewhere")...)
	runCheckoutGit(t, s.repo, "update-ref", "refs/heads/"+s.branch, elsewhere)

	commit := mustPublish(t, s.e, run, receipts)
	if tip := runCheckoutGit(t, s.repo, "rev-parse", "refs/heads/"+s.branch); tip != elsewhere {
		t.Fatalf("the release moved the branch to %s", tip)
	}
	if s.e.hasObject(ctx, s.repo, commit) {
		t.Fatalf("the workspace repository holds the commit %s its branch refused", commit)
	}
	if again := mustPublish(t, s.e, run, receipts); again != commit {
		t.Fatalf("a second release made %s, want %s again", again, commit)
	}
	parent, _, err := s.e.CreateRunCheckout(ctx, "ws1", "run2", "main", "a parent", "")
	if err != nil {
		t.Fatal(err)
	}
	const ref = "refs/remotes/children/run1"
	if got, fetchErr := s.e.FetchCaptured(ctx, "ws1", receipts[0], "run2", ref); fetchErr != nil || got != commit {
		t.Fatalf("a fetch after the branch moved = %q, %v, want %s", got, fetchErr, commit)
	}
	if at := runCheckoutGit(t, parent, "rev-parse", ref); at != commit {
		t.Fatalf("%s = %s, want %s, not the moved tip %s", ref, at, commit, elsewhere)
	}
	if err = s.e.DiscardRunCheckout(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	next := s.reopen(t)
	if got := carriedRefs(t, next)["HEAD"]; got != commit {
		t.Fatalf("the next checkout's carried HEAD = %q, want %s", got, commit)
	}
	if got := runCheckoutGit(t, next, "show", commit+":untracked.txt"); got != "new" {
		t.Fatalf("the held commit's file = %q", got)
	}
}

func TestABranchRewoundOrRenamedAfterACaptureIsLeftAsItIs(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, s carriedSession, tip string){
		"rewound to an ancestor": func(t *testing.T, s carriedSession, _ string) {
			runCheckoutGit(t, s.repo, "update-ref", "refs/heads/"+s.branch, s.base)
		},
		"renamed": func(t *testing.T, s carriedSession, tip string) {
			runCheckoutGit(t, s.repo, "update-ref", "refs/heads/renamed", tip)
			runCheckoutGit(t, s.repo, "update-ref", "-d", "refs/heads/"+s.branch)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newProofSession(t)
			ctx, run := t.Context(), capturedRun(s)
			if _, err := s.e.PublishRunBranch(ctx, run.ID); err != nil {
				t.Fatal(err)
			}
			tip := runCheckoutGit(t, s.repo, "rev-parse", "refs/heads/"+s.branch)
			if tip == s.base {
				t.Fatal("the session's commit was not published before the capture")
			}
			leaveUncommitted(t, s.checkout)
			receipts := mustCapture(t, s.e, run, 2)
			change(t, s, tip)
			heads := runCheckoutGit(t, s.repo, "for-each-ref", "refs/heads/")

			commit := mustPublish(t, s.e, run, receipts)
			if after := runCheckoutGit(t, s.repo, "for-each-ref", "refs/heads/"); after != heads {
				t.Fatalf("the release changed the workspace's branches:\n%s\nwere\n%s", after, heads)
			}
			if s.e.hasObject(ctx, s.repo, commit) {
				t.Fatalf("the workspace repository holds the commit %s no branch took", commit)
			}
			if _, _, err := s.e.CreateRunCheckout(ctx, "ws1", "run2", "main", "a parent", ""); err != nil {
				t.Fatal(err)
			}
			if got, err := s.e.FetchCaptured(ctx, "ws1", receipts[0], "run2", "refs/remotes/children/run1"); err != nil || got != commit {
				t.Fatalf("a fetch of the held commit = %q, %v, want %s", got, err, commit)
			}
		})
	}
}

// A parent takes a released helper's commit from the helper's archive once
// the workspace lost the branch, and is refused, with the reason, when no
// release recorded one.
func TestAReleasedSessionsCommitIsFetchedAfterItsBranchIsGone(t *testing.T) {
	s := newProofSession(t)
	ctx, run := t.Context(), capturedRun(s)
	leaveUncommitted(t, s.checkout)
	receipts := mustCapture(t, s.e, run, 2)
	parent, _, err := s.e.CreateRunCheckout(ctx, "ws1", "run2", "main", "a parent", "")
	if err != nil {
		t.Fatal(err)
	}
	const ref = "refs/remotes/children/run1"
	if _, err = s.e.FetchCaptured(ctx, "ws1", receipts[0], "run2", ref); !errors.Is(err, ErrNoCapturedCommit) {
		t.Fatalf("a fetch before any release = %v, want ErrNoCapturedCommit", err)
	}
	commit := mustPublish(t, s.e, run, receipts)
	if err = s.e.DiscardRunCheckout(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if got, fetchErr := s.e.FetchCaptured(ctx, "ws1", receipts[0], "run2", ref); fetchErr != nil || got != commit {
		t.Fatalf("a fetch from the branch = %q, %v, want %s", got, fetchErr, commit)
	}

	runCheckoutGit(t, s.repo, "update-ref", "-d", "refs/heads/"+s.branch)
	runCheckoutGit(t, s.repo, "reflog", "expire", "--expire=now", "--all")
	runCheckoutGit(t, s.repo, "gc", "--quiet", "--prune=now")
	runCheckoutGit(t, parent, "update-ref", "-d", ref)
	runCheckoutGit(t, parent, "reflog", "expire", "--expire=now", "--all")
	runCheckoutGit(t, parent, "gc", "--quiet", "--prune=now")
	got, err := s.e.FetchCaptured(ctx, "ws1", receipts[0], "run2", ref)
	if err != nil || got != commit {
		t.Fatalf("a fetch after the branch was deleted = %q, %v, want %s", got, err, commit)
	}
	if at := runCheckoutGit(t, parent, "rev-parse", ref); at != commit {
		t.Fatalf("%s = %s, want %s", ref, at, commit)
	}
	if file := runCheckoutGit(t, parent, "show", commit+":untracked.txt"); file != "new" {
		t.Fatalf("the fetched commit's file = %q", file)
	}
	runCheckoutGit(t, parent, "fsck", "--connectivity-only", "--no-dangling")

	other := receipts[0]
	other.Manifest[0] ^= 1
	if _, err = s.e.FetchCaptured(ctx, "ws1", other, "run2", ref); !errors.Is(err, ErrNoCapturedCommit) {
		t.Fatalf("a fetch for an unknown receipt = %v, want ErrNoCapturedCommit", err)
	}
	if _, err = s.e.FetchCaptured(ctx, "ws1", receipts[1], "run2", ref); !errors.Is(err, ErrNoCapturedCommit) {
		t.Fatalf("a fetch for a carry receipt = %v, want ErrNoCapturedCommit", err)
	}
}

func TestAStaleOrIncompleteProofPublishesNothing(t *testing.T) {
	s := newProofSession(t)
	ctx, run := t.Context(), capturedRun(s)
	leaveUncommitted(t, s.checkout)
	older := mustCapture(t, s.e, run, 2)
	newer := mustCapture(t, s.e, run, 3)
	if err := s.e.VerifyCaptured(ctx, run, newer); err != nil {
		t.Fatal(err)
	}
	edit := func(change func(r []artifact.Receipt)) []artifact.Receipt {
		r := append([]artifact.Receipt(nil), newer...)
		change(r)
		return r
	}
	withExtra := *run
	withExtra.Extras = []domain.RunRepo{{Key: "run1-r1", WorkspaceID: "ws1"}}
	nextSandbox := *run
	nextSandbox.VMGeneration++
	for name, c := range map[string]struct {
		run      *domain.Run
		receipts []artifact.Receipt
	}{
		"an earlier capture":           {run, older},
		"another wake":                 {run, edit(func(r []artifact.Receipt) { r[0].Wake, r[1].Wake = 9, 9 })},
		"mixed wakes":                  {run, edit(func(r []artifact.Receipt) { r[1].Wake = 2 })},
		"another time":                 {run, edit(func(r []artifact.Receipt) { r[0].At, r[1].At = r[0].At.Add(time.Second), r[1].At.Add(time.Second) })},
		"a carry of another capture":   {run, []artifact.Receipt{newer[0], older[1]}},
		"no carry":                     {run, newer[:1]},
		"two trees":                    {run, []artifact.Receipt{newer[0], newer[0]}},
		"a proof of another checkout":  {run, edit(func(r []artifact.Receipt) { r[1].Checkout = "run9" })},
		"a park in place of the carry": {run, edit(func(r []artifact.Receipt) { r[1].Kind = "park" })},
		"an unknown tree manifest":     {run, edit(func(r []artifact.Receipt) { r[0].Manifest[0] ^= 1 })},
		"a checkout the proof lacks":   {&withExtra, newer},
		"the session's next sandbox":   {&nextSandbox, newer},
		"another session's proofs":     {&domain.Run{ID: "run2", WorkspaceID: "ws1", VMGeneration: 3}, newer},
		"no proofs":                    {run, nil},
		"another generation":           {run, edit(func(r []artifact.Receipt) { r[0].Generation, r[1].Generation = 4, 4 })},
	} {
		if err := s.e.VerifyCaptured(ctx, c.run, c.receipts); err == nil {
			t.Fatalf("%s: accepted checkout proof", name)
		}
		if commit, err := s.e.PublishCaptured(ctx, c.run, c.receipts, "wip: a task", captureAuthor, nil); err == nil {
			t.Fatalf("%s: PublishCaptured = %s, want it refused", name, commit)
		}
	}
	if _, err := s.e.PublishCaptured(ctx, run, older, "wip: a task", captureAuthor, nil); !errors.Is(err, ErrCaptureStale) {
		t.Fatalf("an earlier capture's proofs = %v, want ErrCaptureStale", err)
	}
	if tip := runCheckoutGit(t, s.repo, "rev-parse", "refs/heads/"+s.branch); tip != s.base {
		t.Fatalf("a refused release moved the branch to %s", tip)
	}
	if refs := runCheckoutGit(t, savedRepo(s.repo, run.ID), "for-each-ref", "--format=%(refname)", capturePins); strings.Contains(refs, captureCommit) {
		t.Fatalf("a refused release built a commit: %s", refs)
	}
	// A later check of the same checkout replaces the capture's carry.
	if _, err := s.e.CheckAndCarry(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.e.PublishCaptured(ctx, run, newer, "wip: a task", captureAuthor, nil); !errors.Is(err, ErrCaptureStale) {
		t.Fatalf("proofs a later carry replaced = %v, want ErrCaptureStale", err)
	}
}

func refusedCapture(t *testing.T, e *Engine, name string, run *domain.Run, c artifact.Capture) error {
	t.Helper()
	receipts, err := e.CaptureWork(t.Context(), run, c)
	if err == nil || receipts != nil {
		t.Fatalf("%s: CaptureWork = %+v, %v, want it refused with no proofs", name, receipts, err)
	}
	return err
}

func TestACaptureThatCannotBeProvenReturnsNoProofs(t *testing.T) {
	s := newProofSession(t)
	run := capturedRun(s)
	refused := func(name string, r *domain.Run, c artifact.Capture) {
		t.Helper()
		_ = refusedCapture(t, s.e, name, r, c)
	}
	live := captureAt(run, 2)
	live.Live = true
	refused("a live capture", run, live)
	refused("no wake count", run, captureAt(run, 0))
	other := captureAt(run, 2)
	other.Generation++
	refused("another sandbox", run, other)
	missing := *run
	missing.Extras = []domain.RunRepo{{Key: "run1-r1", WorkspaceID: "ws1"}}
	refused("a checkout that is gone", &missing, captureAt(&missing, 2))
	repeated := *run
	repeated.Extras = []domain.RunRepo{{Key: run.ID, WorkspaceID: "ws1"}}
	refused("a repeated checkout", &repeated, captureAt(&repeated, 2))
	s.e.cfg.CarryGitWork = false
	refused("a server that carries no git work", run, captureAt(run, 2))
}

func TestStagingWithConflictsIsNotCaptured(t *testing.T) {
	s := newCarriedWorktree(t)
	run := capturedRun(s)
	commitRandom(t, filepath.Join(s.checkout, "wt"), "work", 64)
	unmerged := mergeConflict(t, s.checkout, "in-worktree")
	if err := refusedCapture(t, s.e, "staging with conflicts", run, captureAt(run, 2)); !strings.Contains(err.Error(), ErrStagingUnkept.Error()) {
		t.Fatalf("a capture over conflicts = %v, want it refused for the staging", err)
	}
	if got := runCheckoutGit(t, s.checkout, "ls-files", "--unmerged"); got != unmerged {
		t.Fatalf("the index changed under a refused capture: %q", got)
	}
}

// Two sessions of one workspace are captured and released apart: neither
// release takes the other's proofs or touches its branch.
func TestCapturesOfTwoSessionsStayApart(t *testing.T) {
	s := newProofSession(t)
	ctx, run := t.Context(), capturedRun(s)
	leaveUncommitted(t, s.checkout)
	checkout2, branch2, err := s.e.CreateRunCheckout(ctx, "ws1", "run2", "main", "another task", "")
	if err != nil {
		t.Fatal(err)
	}
	run2 := &domain.Run{ID: "run2", WorkspaceID: "ws1", Branch: branch2, VMGeneration: 3}
	writeCarryFile(t, filepath.Join(checkout2, "theirs.txt"), "theirs\n")
	before := checkoutGitState(t, checkout2)

	receipts := mustCapture(t, s.e, run, 2)
	receipts2 := mustCapture(t, s.e, run2, 2)
	for _, mixed := range [][]artifact.Receipt{receipts2, {receipts[0], receipts2[1]}} {
		if commit, publishErr := s.e.PublishCaptured(ctx, run, mixed, "wip: a task", captureAuthor, nil); publishErr == nil {
			t.Fatalf("PublishCaptured with another session's proofs = %s, want it refused", commit)
		}
	}
	commit := mustPublish(t, s.e, run, receipts)
	if tip := runCheckoutGit(t, s.repo, "rev-parse", "refs/heads/"+branch2); tip != s.base {
		t.Fatalf("the release of one session moved the other's branch to %s", tip)
	}
	if got := checkoutGitState(t, checkout2); got != before {
		t.Fatal("the release of one session changed the other's checkout")
	}
	commit2 := mustPublish(t, s.e, run2, receipts2)
	if got := runCheckoutGit(t, s.repo, "ls-tree", "--name-only", commit2); !strings.Contains(got, "theirs.txt") || strings.Contains(got, "untracked.txt") {
		t.Fatalf("the second session's commit holds %q", got)
	}
	if got := runCheckoutGit(t, s.repo, "ls-tree", "--name-only", commit); strings.Contains(got, "theirs.txt") {
		t.Fatalf("the first session's commit holds the other's file: %q", got)
	}
}

// An extra repository is captured and released with its session: one set
// of proofs covers both, and each branch gets its own commit.
func TestAnExtraRepositoryIsCapturedAndReleasedWithItsSession(t *testing.T) {
	e, repo := carryEngine(t)
	e.cfg.CarryGitWork = true
	ctx := t.Context()
	if _, err := e.InitWorkspaceRepo(ctx, "ws2"); err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws2")
	repo2, err := e.repoPath("ws2")
	if err != nil {
		t.Fatal(err)
	}
	const id, extra domain.RunID = "run-a", "run-a-r1"
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", id, "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	checkout2, branch2, err := e.CreateRunCheckout(ctx, "ws2", extra, "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	writeCarryFile(t, filepath.Join(checkout, "main.txt"), "main\n")
	writeCarryFile(t, filepath.Join(checkout2, "extra.txt"), "extra\n")
	run := &domain.Run{ID: id, WorkspaceID: "ws1", Branch: branch, VMGeneration: 1, Extras: []domain.RunRepo{{Key: extra, WorkspaceID: "ws2", Branch: branch2}}}

	receipts := mustCapture(t, e, run, 5)
	if err = artifact.VerifyDelete(id, 1, 5, artifact.Digest{}, []domain.RunID{id, extra}, receipts); err != nil {
		t.Fatalf("the proofs do not cover both checkouts: %v", err)
	}
	if commit, publishErr := e.PublishCaptured(ctx, run, receipts[:2], "wip: a task", captureAuthor, nil); publishErr == nil {
		t.Fatalf("PublishCaptured without the extra repository's proofs = %s, want it refused", commit)
	}
	alone := *run
	alone.Extras = nil
	if commit, publishErr := e.PublishCaptured(ctx, &alone, receipts[:2], "wip: a task", captureAuthor, nil); publishErr == nil {
		t.Fatalf("PublishCaptured for a smaller inventory = %s, want it refused", commit)
	}
	commit := mustPublish(t, e, run, receipts)
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != commit {
		t.Fatalf("the session's branch is at %s, want the returned commit %s", tip, commit)
	}
	if got := runCheckoutGit(t, repo, "show", commit+":main.txt"); got != "main" {
		t.Fatalf("main.txt = %q", got)
	}
	if got := runCheckoutGit(t, repo2, "show", "refs/heads/"+branch2+":extra.txt"); got != "extra" {
		t.Fatalf("extra.txt on the extra repository's branch = %q", got)
	}
}

func TestACaptureAndItsReleaseAreOnDiskBeforeTheyAreReported(t *testing.T) {
	s := newProofSession(t)
	run := capturedRun(s)
	leaveUncommitted(t, s.checkout)
	synced := map[string]bool{}
	s.e.synced = func(path string) error {
		synced[path] = true
		return nil
	}
	archive := savedRepo(s.repo, run.ID)
	allSynced := func(when string, under ...string) {
		t.Helper()
		for _, part := range under {
			err := filepath.WalkDir(filepath.Join(archive, filepath.FromSlash(part)), func(path string, _ fs.DirEntry, err error) error {
				if err == nil && !synced[path] {
					t.Errorf("%s, %s was not synced", when, path)
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		}
	}

	receipts := mustCapture(t, s.e, run, 2)
	allSynced("after a capture", "refs/cloudfield", "objects/pack", "objects/info")
	for _, dir := range []string{captureDir(archive, run.ID), carryDir(archive, run.ID), archive, filepath.Dir(archive), s.repo} {
		if !synced[dir] {
			t.Errorf("after a capture, the folder %s was not synced", dir)
		}
	}

	commit := mustPublish(t, s.e, run, receipts)
	allSynced("after a release", "refs/cloudfield")
	if loose := filepath.Join(archive, "objects", commit[:2], commit[2:]); !synced[loose] {
		t.Errorf("after a release, the commit %s was not synced", loose)
	}
}

func TestACaptureThatFailsKeepsTheOneBeforeItAndLeavesNoPins(t *testing.T) {
	s := newProofSession(t)
	ctx, run := t.Context(), capturedRun(s)
	leaveUncommitted(t, s.checkout)
	receipts := mustCapture(t, s.e, run, 2)
	archive := savedRepo(s.repo, run.ID)
	pins := func() string {
		return runCheckoutGit(t, archive, "for-each-ref", "--format=%(refname)", carryPins, capturePins)
	}
	kept := pins()

	failed := errors.New("the disk refused a sync")
	for name, under := range map[string]string{"a carry": carryPins, "a capture": capturePins} {
		s.e.synced = func(path string) error {
			if strings.HasPrefix(path, pinsPath(archive, under)+string(filepath.Separator)) {
				return failed
			}
			return nil
		}
		var left string
		for wake := uint64(3); wake < 6; wake++ {
			if got, err := s.e.CaptureWork(ctx, run, captureAt(run, wake)); !errors.Is(err, failed) || got != nil {
				t.Fatalf("a capture whose sync of %s failed = %v, %v, want no proofs and the failure", name, got, err)
			}
			now := pins()
			for pin := range strings.SplitSeq(kept, "\n") {
				if !strings.Contains(now, pin) {
					t.Fatalf("a failed capture dropped the pin %s of the capture before it", pin)
				}
			}
			if wake > 3 && len(strings.Fields(now)) > len(strings.Fields(left)) {
				t.Fatalf("failed captures left more pins each time:\n%s\nafter\n%s", now, left)
			}
			left = now
		}
	}

	s.e.synced = nil
	commit := mustPublish(t, s.e, run, receipts)
	if got := runCheckoutGit(t, archive, "show", commit+":staged.txt"); got != "v2" {
		t.Fatalf("the capture before the failures released staged.txt = %q, want v2", got)
	}
	mustCapture(t, s.e, run, 6)
	if left := len(strings.Fields(pins())); left > len(strings.Fields(kept)) {
		t.Fatalf("a capture after the failures left %d pins, want at most the %d of one capture", left, len(strings.Fields(kept)))
	}
}
