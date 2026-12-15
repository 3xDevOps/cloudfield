package sshd

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func (g *fakeGit) ObjectsRefused(run domain.RunID) (domain.WorkspaceID, events.DiffNotCurrent, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	state, ok := g.refused[run]
	return "", state, ok
}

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

// An open session whose diff a refusal stopped is its owner's row, since the
// refusal began, with the refusal's way out, and its record says the same;
// a state recorded without that time is since the diff stopped being
// current. With none it has no row.
func TestAttentionListsARefusedCheckout(t *testing.T) {
	e := newTestEnv(t, nil)
	if it, ok := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[e.run.ID]; ok {
		t.Fatalf("a working session is listed: %+v", it)
	}
	notCurrent := time.Date(2026, 12, 15, 2, 0, 0, 0, time.UTC)
	refusedAt := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	ceiling := "the check of the 2048-byte pack passed its 2h0m0s limit, the longest a check gets: split it in the session with git repack -a -d --max-pack-size=64m, or close the session and Discard its checkout"
	for _, c := range []struct {
		state events.DiffNotCurrent
		since time.Time
	}{
		{events.DiffNotCurrent{Since: notCurrent, Error: ceiling, Refused: true, RefusedSince: refusedAt}, refusedAt},
		{events.DiffNotCurrent{Since: notCurrent, Error: ceiling}, notCurrent},
	} {
		e.git.mu.Lock()
		e.git.refused = map[domain.RunID]events.DiffNotCurrent{e.run.ID: c.state}
		e.git.mu.Unlock()
		it := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[e.run.ID]
		if it.Kind != protocol.AttentionKindCheckoutRefused || it.Reason != "Diff not current: "+ceiling || it.Since != c.since.Format(time.RFC3339Nano) {
			t.Fatalf("refused checkout item = %+v, want its owner's checkout-refused row since %s", it, c.since)
		}
		if got := e.srv.runSnapshot(e.run).CheckoutRefused; got == nil || got.Error != ceiling || got.Since != c.since.Format(time.RFC3339Nano) {
			t.Fatalf("session record's checkout_refused = %+v, want the refusal since %s", got, c.since)
		}
	}
}
