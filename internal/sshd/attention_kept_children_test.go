package sshd

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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

func TestKeptCheckoutsStayInSessionHistory(t *testing.T) {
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
	if _, ok := items[detached.ID]; ok {
		t.Errorf("detached subsession listed: %+v", items)
	}
	f.end(f.parent)
	f.keep(f.parent)
	if got := f.items(); len(got) != 0 {
		t.Fatalf("after parent ended: %+v", got)
	}
	for _, run := range []*domain.Run{f.parent, attached, detached} {
		record := assistantRun(t, f.testEnv, f.member.ID, run.ID)
		if len(record.PublishRefusals) != 1 || !record.PublishRefusals[0].Kept || record.PublishRefusals[0].Branch != run.Branch {
			t.Errorf("run.get lost the retained checkout of %s: %+v", run.ID, record.PublishRefusals)
		}
	}
}
