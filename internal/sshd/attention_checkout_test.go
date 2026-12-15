package sshd

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// An ended session whose checkout the server keeps is its owner's row, in
// place of its ended row, since the session ended; one whose checkout the
// server no longer keeps, an archived one and another member's are not.
func TestAttentionListsAKeptCheckout(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	now := time.Now().UTC()
	ended := func(task string, kept bool) *domain.Run {
		t.Helper()
		run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: task, Harness: "claude", Mode: domain.LaunchACP, ACP: true,
			Status: domain.RunRunning, Branch: "cloudfield/" + task, Worktree: "/data/checkouts/" + task}
		if err := e.store.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.UpdateRunStatus(ctx, run.ID, domain.RunInterrupted, "server restarted", "", nil, &now); err != nil {
			t.Fatal(err)
		}
		if err := e.db.SetPublishRefusal(ctx, domain.PublishRefusal{Run: run.ID, Key: run.ID, Workspace: e.ws.ID, Branch: run.Branch,
			Outcome: domain.PublishCheckoutKept, Failure: "a stash holds work", UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		e.runs.mu.Lock()
		if e.runs.refusals == nil {
			e.runs.refusals = map[domain.RunID][]protocol.PublishRefusal{}
		}
		e.runs.refusals[run.ID] = []protocol.PublishRefusal{{Branch: run.Branch, Outcome: string(domain.PublishCheckoutKept), Error: "a stash holds work", Kept: kept}}
		e.runs.mu.Unlock()
		return run
	}
	kept, gone, shelved := ended("kept", true), ended("gone", false), ended("shelved", true)
	if _, err := e.db.SetRunArchived(ctx, shelved.ID, &now); err != nil {
		t.Fatal(err)
	}

	items := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})
	if it := items[kept.ID]; it.Kind != protocol.AttentionKindCheckoutKept || it.Reason != "Checkout kept for branch cloudfield/kept: a stash holds work" || it.Since == "" {
		t.Errorf("kept checkout item = %+v, want its owner's checkout-kept row with when the session ended", it)
	}
	if it := items[gone.ID]; it.Kind != protocol.AttentionKindEnded {
		t.Errorf("a session whose checkout is not kept = %+v, want its ended row", it)
	}
	if it, ok := items[shelved.ID]; ok {
		t.Errorf("an archived session is listed: %+v", it)
	}
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if it, ok := attentionItems(t, e, bob.ID, protocol.AttentionListParams{})[kept.ID]; ok {
		t.Errorf("another member is asked about the owner's kept checkout: %+v", it)
	}
}
