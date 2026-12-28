package scheduler

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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
