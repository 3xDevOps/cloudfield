package sshd

import (
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// keptFamily is a parent session and what its subsessions leave behind.
type keptFamily struct {
	*testEnv
	t      *testing.T
	parent *domain.Run
}

func newKeptFamily(t *testing.T) keptFamily {
	t.Helper()
	f := keptFamily{testEnv: newTestEnv(t, nil), t: t}
	f.parent = f.session("lead")
	if err := f.store.CreateRun(t.Context(), f.parent); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f keptFamily) session(task string) *domain.Run {
	return &domain.Run{WorkspaceID: f.ws.ID, MemberID: f.member.ID, Task: task, Harness: "claude", Mode: domain.LaunchACP, ACP: true,
		Status: domain.RunRunning, Branch: "cloudfield/" + task, Worktree: "/data/checkouts/" + task}
}

func (f keptFamily) end(run *domain.Run) {
	f.t.Helper()
	now := time.Now().UTC()
	if _, err := f.store.UpdateRunStatus(f.t.Context(), run.ID, domain.RunInterrupted, "server restarted", "", nil, &now); err != nil {
		f.t.Fatal(err)
	}
}

// keep has the server keep the checkout of run for a stash.
func (f keptFamily) keep(run *domain.Run) {
	f.t.Helper()
	if err := f.db.SetPublishRefusal(f.t.Context(), domain.PublishRefusal{Run: run.ID, Key: run.ID, Workspace: f.ws.ID, Branch: run.Branch,
		Outcome: domain.PublishCheckoutKept, Failure: "a stash holds work", UpdatedAt: time.Now().UTC()}); err != nil {
		f.t.Fatal(err)
	}
	f.runs.mu.Lock()
	defer f.runs.mu.Unlock()
	if f.runs.refusals == nil {
		f.runs.refusals = map[domain.RunID][]protocol.PublishRefusal{}
	}
	f.runs.refusals[run.ID] = []protocol.PublishRefusal{{Branch: run.Branch, Outcome: string(domain.PublishCheckoutKept), Error: "a stash holds work", Kept: true}}
}

// child is an ended subsession of the parent whose checkout is kept.
func (f keptFamily) child(task string) *domain.Run {
	f.t.Helper()
	reserved, _, err := f.db.ReserveChild(f.t.Context(), &domain.ChildReservation{
		ParentRunID: f.parent.ID, RootRunID: f.parent.ID, TreeKey: string(f.parent.ID), WorkspaceID: f.ws.ID,
		OwnerID: f.member.ID, AccountID: f.member.ID, Harness: "claude", Mode: domain.LaunchACP, Task: task,
		IdempotencyKey: task, RequestHash: task,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	run := f.session(task)
	run.ID = reserved.RunID
	if err = f.db.CreateRunWithID(f.t.Context(), run); err != nil {
		f.t.Fatal(err)
	}
	f.end(run)
	f.keep(run)
	return run
}

func (f keptFamily) items() map[domain.RunID]protocol.AttentionItem {
	f.t.Helper()
	return attentionItems(f.t, f.testEnv, f.member.ID, protocol.AttentionListParams{})
}

// A subsession's kept checkout is its open parent's to settle: the person
// has no row for it. A detached subsession's is the person's, as any other
// session's is.
func TestAKeptCheckoutOfASubsessionIsItsOpenParents(t *testing.T) {
	f := newKeptFamily(t)
	attached, detached := f.child("attached"), f.child("detached")
	// A handoff detaches a subsession, and handing it back leaves it so.
	_, bob := addMember(t, f.testEnv, "Bob", domain.RoleCollaborator, false)
	for _, owner := range []domain.MemberID{bob.ID, f.member.ID} {
		if err := f.db.TransferRun(t.Context(), detached.ID, owner); err != nil {
			t.Fatal(err)
		}
	}
	items := f.items()
	if it, ok := items[attached.ID]; ok {
		t.Errorf("a subsession of an open session is listed: %+v", it)
	}
	if it, ok := items[f.parent.ID]; ok {
		t.Errorf("the open parent is listed: %+v", it)
	}
	if it := items[detached.ID]; it.Kind != protocol.AttentionKindCheckoutKept || it.Reason != "Checkout kept for branch cloudfield/detached: a stash holds work" {
		t.Errorf("a detached subsession = %+v, want its own checkout-kept row", it)
	}
}

// Once the parent ended, the person has one row for it that lists each of
// its subsessions' kept checkouts, in place of a row for each and of the
// parent's own; one its member archived is left out.
func TestAnEndedParentsKeptCheckoutsAreOneRow(t *testing.T) {
	f := newKeptFamily(t)
	first, second, shelved := f.child("first"), f.child("second"), f.child("shelved")
	now := time.Now()
	if _, err := f.db.SetRunArchived(t.Context(), shelved.ID, &now); err != nil {
		t.Fatal(err)
	}
	f.end(f.parent)
	want := []protocol.AttentionKept{
		{RunID: string(first.ID), Title: "first", Branch: "cloudfield/first", Reason: "a stash holds work"},
		{RunID: string(second.ID), Title: "second", Branch: "cloudfield/second", Reason: "a stash holds work"},
	}
	check := func(reason string) {
		t.Helper()
		items := f.items()
		it := items[f.parent.ID]
		if it.Kind != protocol.AttentionKindCheckoutKept || it.Title != "lead" || it.Reason != reason || it.Since == "" || !slices.Equal(it.Kept, want) {
			t.Errorf("the ended parent = %+v, want its checkout-kept row %q listing %+v", it, reason, want)
		}
		if len(items) != 1 {
			t.Errorf("items = %+v, want the parent's alone", items)
		}
	}
	check("Checkouts kept for 2 subsessions")
	f.keep(f.parent)
	check("Checkout kept for branch cloudfield/lead: a stash holds work, and for 2 subsessions")
}

// A deleted parent has no page to open, so the oldest of its subsessions
// carries the one row.
func TestADeletedParentsKeptCheckoutsAreOneRow(t *testing.T) {
	f := newKeptFamily(t)
	first, second := f.child("first"), f.child("second")
	f.end(f.parent)
	if err := f.store.DeleteRun(t.Context(), f.parent.ID); err != nil {
		t.Fatal(err)
	}
	items := f.items()
	it := items[first.ID]
	if len(items) != 1 || it.Reason != "Checkouts kept for 2 subsessions" || len(it.Kept) != 2 ||
		it.Kept[0].RunID != string(first.ID) || it.Kept[1].RunID != string(second.ID) {
		t.Errorf("items = %+v, want one row under the oldest subsession that lists both", items)
	}
}

// Two repositories of one subsession can have the same branch name, so
// each of its entries names its repository.
func TestAKeptRepositoryIsNamed(t *testing.T) {
	f := newKeptFamily(t)
	docs := &domain.Workspace{Name: "docs", BaseBranch: "main"}
	if err := f.store.CreateWorkspace(t.Context(), docs); err != nil {
		t.Fatal(err)
	}
	run := f.child("both")
	key := domain.RepoKey(run.ID, 1)
	if err := f.db.SetRunRepos(t.Context(), run.ID, []domain.RunRepo{{WorkspaceID: docs.ID, Name: "docs", Path: "/repos/docs", Branch: run.Branch, BaseBranch: "main"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.SetPublishRefusal(t.Context(), domain.PublishRefusal{Run: run.ID, Key: key, Workspace: docs.ID, Branch: run.Branch,
		Outcome: domain.PublishCheckoutKept, Failure: "a dirty worktree", UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	f.end(f.parent)
	want := []protocol.AttentionKept{
		{RunID: string(run.ID), Title: "both", Repository: f.ws.Name, Branch: run.Branch, Reason: "a stash holds work"},
		{RunID: string(run.ID), Title: "both", Repository: "docs", Branch: run.Branch, Reason: "a dirty worktree"},
	}
	if it := f.items()[f.parent.ID]; !slices.Equal(it.Kept, want) || it.Reason != "Checkouts kept for 1 subsession" {
		t.Fatalf("item = %+v, want both repositories of the one subsession named: %+v", it, want)
	}
}

// Archiving the ended parent puts away its own row and not its subsessions'
// checkouts, which are then listed as a deleted parent's are.
func TestAnArchivedParentsKeptCheckoutsAreOneRow(t *testing.T) {
	f := newKeptFamily(t)
	shelved, first, second := f.child("shelved"), f.child("first"), f.child("second")
	f.end(f.parent)
	f.keep(f.parent)
	now := time.Now()
	for _, run := range []*domain.Run{f.parent, shelved} {
		if _, err := f.db.SetRunArchived(t.Context(), run.ID, &now); err != nil {
			t.Fatal(err)
		}
	}
	items := f.items()
	it := items[first.ID]
	if len(items) != 1 || it.Title != "first" || it.Reason != "Checkouts kept for 2 subsessions" || len(it.Kept) != 2 ||
		it.Kept[0].RunID != string(first.ID) || it.Kept[1].RunID != string(second.ID) {
		t.Errorf("items = %+v, want one row under the oldest unarchived subsession that lists both", items)
	}
}
