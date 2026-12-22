package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// keptChild is a parent session and its ended subsession, whose checkout,
// a folder on the server, is kept for what leave put in it.
func keptChild(t *testing.T, e *testEnv, leave func(checkout string)) (parent, child *domain.Run) {
	t.Helper()
	parent, child = childOf(t, e, domain.LaunchOptions{})
	leave(child.Worktree)
	child = closeEnded(t, e, child)
	e.sched.sweepKept(t, t.Context())
	if rows := e.refusals(t, child.ID); len(rows) != 1 || rows[0].Outcome != domain.PublishCheckoutKept {
		t.Fatalf("rows after the end %+v, want the checkout kept", rows)
	}
	return parent, child
}

// childOf is a parent session and its running subsession, launched with
// opts.
func childOf(t *testing.T, e *testEnv, opts domain.LaunchOptions) (parent, child *domain.Run) {
	t.Helper()
	launch := func(task string, opts domain.LaunchOptions) *domain.Run {
		t.Helper()
		run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, task, "fake", domain.LaunchTUI, opts)
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	parent, child = launch("lead", domain.LaunchOptions{}), launch("review", opts)
	if _, _, err := e.db.ReserveChild(t.Context(), &domain.ChildReservation{RunID: child.ID, ParentRunID: parent.ID, RootRunID: parent.ID,
		TreeKey: string(parent.ID), WorkspaceID: e.ws.ID, OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "fake", Mode: domain.LaunchTUI,
		IdempotencyKey: "review", RequestHash: "review"}); err != nil {
		t.Fatal(err)
	}
	return parent, child
}

func stashed(t *testing.T) func(string) {
	return func(checkout string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(checkout, "parked.txt"), []byte("parked\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, checkout, "add", "parked.txt")
		runGit(t, checkout, "stash")
	}
}

// A parent's discard deletes its ended subsession's kept checkout, and both
// sessions' timelines say that the parent did it and what is gone. One
// whose subsession a handoff detaches meanwhile deletes nothing.
func TestAParentDiscardsItsSubsessionsKeptCheckout(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	seed(e.ws.ID)
	ctx := t.Context()
	parent, child := keptChild(t, e, stashed(t))
	detached := errors.New("detached meanwhile")
	if _, err := e.sched.DiscardKeptForParent(ctx, child.ID, parent.ID, func() error { return detached }); !errors.Is(err, detached) {
		t.Fatalf("a discard of a detached subsession = %v, want %v", err, detached)
	}
	if _, err := os.Stat(child.Worktree); err != nil {
		t.Fatalf("a refused discard removed the checkout: %v", err)
	}

	sub := e.subscribe(t)
	held, err := e.sched.DiscardKeptForParent(ctx, child.ID, parent.ID, func() error { return nil })
	if err != nil || len(held) != 1 || held[0].Branch != child.Branch || !strings.Contains(held[0].Reason, "a stash") {
		t.Fatalf("DiscardKeptForParent = %+v, %v; want what branch %s's checkout held", held, err, child.Branch)
	}
	if _, err = os.Stat(child.Worktree); !os.IsNotExist(err) {
		t.Fatalf("the discarded checkout is still there: %v", err)
	}
	if rows := e.refusals(t, child.ID); len(rows) != 0 {
		t.Fatalf("rows after the discard %+v, want none", rows)
	}
	if note := agentNote(t, sub, child.ID, "Discarded the checkout"); !strings.Contains(note, "as its parent session "+string(parent.ID)+" asked") || !strings.Contains(note, "a stash") {
		t.Fatalf("the subsession notes %q, want its parent named and what is gone", note)
	}
	if note := agentNote(t, sub, parent.ID, "This session discarded"); !strings.Contains(note, "subsession "+string(child.ID)) || !strings.Contains(note, "a stash") {
		t.Fatalf("the parent notes %q, want the subsession named and what is gone", note)
	}
	var perr *protocol.Error
	if _, err = e.sched.DiscardKeptForParent(ctx, child.ID, parent.ID, func() error { return nil }); !errors.As(err, &perr) || perr.Code != protocol.CodeInvalidState {
		t.Fatalf("a second discard = %v; want it refused, nothing being kept", err)
	}
}

// A parent's keep puts a stash and a detached linked worktree's commits on
// branches of the workspace, removes the checkout by the rule every removal
// goes by, and says on both sessions which branch holds what.
func TestAParentKeepsItsSubsessionsWork(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	seed(e.ws.ID)
	ctx := t.Context()
	var stash, reviewed string
	parent, child := keptChild(t, e, func(checkout string) {
		stashed(t)(checkout)
		stash = runGit(t, checkout, "rev-parse", "stash@{0}")
		// Outside the checkout: git here runs in no view, so files of one
		// inside are not carried.
		wt := filepath.Join(t.TempDir(), "wt")
		runGit(t, checkout, "worktree", "add", "--quiet", "--detach", wt)
		runGit(t, wt, "commit", "--quiet", "--allow-empty", "-m", "reviewed")
		reviewed = runGit(t, wt, "rev-parse", "HEAD")
	})
	sub := e.subscribe(t)
	branches, err := e.sched.KeepForParent(ctx, child.ID, parent.ID, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	prefix := "cloudfield/kept/" + string(child.ID) + "/"
	want := []protocol.ChildKeptBranch{
		{Branch: prefix + "stash/0", Commit: stash, Holds: "stash@{0}"},
		{Branch: prefix + "worktree/wt", Commit: reviewed, Holds: `linked worktree "wt"`},
	}
	if !slices.Equal(branches, want) {
		t.Fatalf("KeepForParent = %+v, want %+v", branches, want)
	}
	if _, err = os.Stat(child.Worktree); !os.IsNotExist(err) {
		t.Fatalf("the checkout is still there: %v", err)
	}
	if rows := e.refusals(t, child.ID); len(rows) != 0 {
		t.Fatalf("rows after the keep %+v, want none", rows)
	}
	if note := agentNote(t, sub, child.ID, "Put the work"); !strings.Contains(note, "parent session "+string(parent.ID)) || !strings.Contains(note, prefix+"stash/0: stash@{0}") {
		t.Fatalf("the subsession notes %q", note)
	}
	if note := agentNote(t, sub, parent.ID, "This session put the work"); !strings.Contains(note, "subsession "+string(child.ID)) || !strings.Contains(note, prefix+"worktree/wt") {
		t.Fatalf("the parent notes %q", note)
	}
	if _, err = e.sched.KeepForParent(ctx, child.ID, parent.ID, func() error { return nil }); err == nil || !strings.Contains(err.Error(), "has no kept checkout") {
		t.Fatalf("a second keep = %v, want it refused", err)
	}
}

// A keep that cannot put everything on branches makes none, removes
// nothing, and leaves the row as it was.
func TestAParentsKeepRefusesWhatNoBranchHolds(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	seed(e.ws.ID)
	parent, child := keptChild(t, e, func(checkout string) {
		stashed(t)(checkout)
		wt := filepath.Join(t.TempDir(), "wt")
		runGit(t, checkout, "worktree", "add", "--quiet", "--detach", wt)
		if err := os.WriteFile(filepath.Join(checkout, ".git", "worktrees", "wt", "MERGE_HEAD"), []byte(runGit(t, checkout, "rev-parse", "HEAD")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	before := e.refusals(t, child.ID)
	_, err := e.sched.KeepForParent(t.Context(), child.ID, parent.ID, func() error { return nil })
	if err == nil || !strings.Contains(err.Error(), "a merge") || !strings.Contains(err.Error(), "stays") {
		t.Fatalf("keep of a merge in progress = %v, want it refused with the merge named", err)
	}
	if _, err = os.Stat(filepath.Join(child.Worktree, ".git", "refs", "stash")); err != nil {
		t.Fatalf("the refused keep lost the stash: %v", err)
	}
	if after := e.refusals(t, child.ID); !slices.Equal(after, before) {
		t.Fatalf("rows after a refused keep = %+v, want %+v", after, before)
	}
}

// copyingGit records whose VM checkouts an end copied, and whether each VM
// still served then. Every copy fails.
type copyingGit struct {
	*vmCheckoutGit
	mu     sync.Mutex
	copied map[domain.RunID]bool
}

func (g *copyingGit) CopyUncarried(_ context.Context, run domain.RunID) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.copied[run] = g.rt.serves(run)
	return errors.New("no space left on device")
}

// The end of an attached subsession copies its VM's work while the VM
// serves, for its open parent to keep. A failed copy changes nothing of the
// end. No other session's end makes one.
func TestOnlyASubsessionsEndCopiesItsVMsWork(t *testing.T) {
	t.Parallel()
	g := &copyingGit{copied: map[domain.RunID]bool{}}
	e, _, _, _ := newVMEnv(t, func(cfg *Config) {
		g.vmCheckoutGit = cfg.Git.(*vmCheckoutGit)
		cfg.Git = g
	})
	parent, child, detached := e.launchACP(t, "say pong"), e.launchACP(t, "say pong"), e.launchACP(t, "say pong")
	for _, run := range []domain.RunID{child.ID, detached.ID} {
		if _, _, err := e.db.ReserveChild(t.Context(), &domain.ChildReservation{RunID: run, ParentRunID: parent.ID, RootRunID: parent.ID,
			TreeKey: string(parent.ID), WorkspaceID: e.ws.ID, OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "claude", Mode: domain.LaunchACP,
			IdempotencyKey: string(run), RequestHash: string(run)}); err != nil {
			t.Fatal(err)
		}
	}
	// A handoff detaches a subsession, and handing it back leaves it so.
	bob := &domain.Member{DisplayName: "Bob", PublicKey: testPublicKey(t), Color: "#e6194b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(t.Context(), bob); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []domain.MemberID{bob.ID, e.member.ID} {
		if err := e.db.TransferRun(t.Context(), detached.ID, owner); err != nil {
			t.Fatal(err)
		}
	}
	for _, run := range []*domain.Run{child, detached, parent} {
		waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
		if row := closeEnded(t, e, run); row.Status != domain.RunAbandoned || row.Worktree != "" {
			t.Fatalf("the ended session = %+v, want it closed with its checkout gone", row)
		}
	}
	if len(g.copied) != 1 || !g.copied[child.ID] {
		t.Fatalf("copied while the VM served = %v, want subsession %s alone", g.copied, child.ID)
	}
}
