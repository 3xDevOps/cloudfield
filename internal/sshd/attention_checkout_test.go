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

// An open session whose diff a refusal stopped is its owner's row, read
// from the store alone, so no watch need run, since the time the store
// keeps, with the refusal's way out and the VM's own words; its record says
// the same. Another member has no row, and a session whose diff is current
// again none either.
func TestAttentionListsARefusedCheckout(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	if it, ok := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[e.run.ID]; ok {
		t.Fatalf("a working session is listed: %+v", it)
	}
	refusedAt := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	ceiling := "the check of the 2048-byte pack passed its 2h0m0s limit, the longest a check gets: split it in the session with git repack -a -d --max-pack-size=64m, or close the session and Discard its checkout"
	if err := e.db.SetCheckoutRefused(ctx, e.run.ID, e.run.ID, refusedAt, ceiling, "git fsck: missing blob"); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetCheckoutRefused(ctx, e.run.ID, e.run.ID, refusedAt.Add(time.Hour), ceiling, "git fsck: missing blob"); err != nil {
		t.Fatal(err)
	}
	want := refusedAt.Format(time.RFC3339Nano)
	it := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[e.run.ID]
	if it.Kind != protocol.AttentionKindCheckoutRefused || it.Reason != "Diff not current: "+ceiling+" Reported by the session: git fsck: missing blob" || it.Since != want {
		t.Fatalf("refused checkout item = %+v, want its owner's checkout-refused row since %s", it, want)
	}
	if got := e.srv.runSnapshot(ctx, e.member.ID, e.run).CheckoutRefused; got == nil || got.Error != ceiling || got.Reported != "git fsck: missing blob" || got.Since != want {
		t.Fatalf("session record's checkout_refused = %+v, want the refusal since %s", got, want)
	}
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if it, ok := attentionItems(t, e, bob.ID, protocol.AttentionListParams{})[e.run.ID]; ok {
		t.Errorf("another member is asked about the owner's refused checkout: %+v", it)
	}
	if err := e.db.EndCheckoutRefusal(ctx, e.run.ID); err != nil {
		t.Fatal(err)
	}
	if it, ok := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[e.run.ID]; ok {
		t.Fatalf("a session whose diff is current again is listed: %+v", it)
	}
	if got := e.srv.runSnapshot(ctx, e.member.ID, e.run).CheckoutRefused; got != nil {
		t.Fatalf("session record's checkout_refused once current = %+v", got)
	}
}

// An outcome the agent reported comes before a refused checkout while it
// awaits its owner: an unseen failure and a success awaiting review are
// listed as themselves, and once the failure is seen or the success
// reviewed the refused checkout is, since the time the store keeps.
func TestAReportedOutcomeComesBeforeARefusedCheckout(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	refusedAt := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	if err := e.db.SetCheckoutRefused(ctx, e.run.ID, e.run.ID, refusedAt, "the checkout's object file is cut short", ""); err != nil {
		t.Fatal(err)
	}
	refused := func(state string) {
		t.Helper()
		if it := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[e.run.ID]; it.Kind != protocol.AttentionKindCheckoutRefused ||
			it.Since != refusedAt.Format(time.RFC3339Nano) {
			t.Fatalf("a refused checkout beside %s is listed as %+v, want the refused checkout since %s", state, it, refusedAt)
		}
	}
	if _, err := e.db.FinishRunReported(ctx, e.run.ID, domain.RunNeedsAttention, "agent reported failure", domain.ActivityFailed, nil, nil); err != nil {
		t.Fatal(err)
	}
	if it := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[e.run.ID]; it.Kind != protocol.AttentionKindFailed {
		t.Fatalf("a refused checkout beside an unseen failure is listed as %+v, want the failure", it)
	}
	if _, err := e.db.ClearRunOutcomeUnseen(ctx, e.run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	refused("a seen failure")
	if _, err := e.db.FinishRunReported(ctx, e.run.ID, domain.RunNeedsAttention, "agent reported success", domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	if it := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[e.run.ID]; it.Kind != protocol.AttentionKindReady {
		t.Fatalf("a refused checkout beside a success awaiting review is listed as %+v, want the success", it)
	}
	if _, _, err := e.db.SetRunReview(ctx, e.run.ID, domain.ReviewAccepted, domain.ReviewReady); err != nil {
		t.Fatal(err)
	}
	refused("a reviewed success")
}
