package sshd

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A session the server ended is its owner's to open: they believe it is
// working. One the owner or anyone else opened, one that failed by its
// agent's own report, and a subsession whose parent is still open are not.
func TestAttentionListsASessionTheServerEnded(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	now := time.Now().UTC()
	end := func(run *domain.Run, status domain.RunStatus, reason string) {
		t.Helper()
		if run.ID == "" {
			if err := e.store.CreateRun(ctx, run); err != nil {
				t.Fatal(err)
			}
		} else if err := e.db.CreateRunWithID(ctx, run); err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.UpdateRunStatus(ctx, run.ID, status, reason, "", nil, &now); err != nil {
			t.Fatal(err)
		}
	}
	session := func(task string) *domain.Run {
		return &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: task, Harness: "claude", Mode: domain.LaunchACP, ACP: true,
			Status: domain.RunRunning, Branch: "cloudfield/" + task, BaseCommit: "aaaa"}
	}
	bare := session("bare")
	end(bare, domain.RunInterrupted, "server restarted: container exited 255")
	work := session("work")
	work.LastCommit = "bbbb"
	end(work, domain.RunInterrupted, "server restarted")
	failed := session("failed")
	end(failed, domain.RunFailed, "agent exited 2: boom")
	opened := session("opened")
	end(opened, domain.RunInterrupted, "server restarted")
	if _, err := e.store.ClearRunFinishUnopened(ctx, opened.ID); err != nil {
		t.Fatal(err)
	}
	parent := session("parent")
	if err := e.store.CreateRun(ctx, parent); err != nil {
		t.Fatal(err)
	}
	reserved, _, err := e.db.ReserveChild(ctx, &domain.ChildReservation{
		ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: e.ws.ID,
		OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "claude", Mode: domain.LaunchACP, Task: "child",
		IdempotencyKey: "child", RequestHash: "child",
	})
	if err != nil {
		t.Fatal(err)
	}
	child := session("child")
	child.ID = reserved.RunID
	end(child, domain.RunInterrupted, "server restarted")

	// Old history is not listed, and neither is one a member archived,
	// restored or not: archiving it was dealing with it.
	old := session("old")
	if err := e.store.CreateRun(ctx, old); err != nil {
		t.Fatal(err)
	}
	longAgo := now.Add(-8 * 24 * time.Hour)
	if _, err := e.store.UpdateRunStatus(ctx, old.ID, domain.RunInterrupted, "server restarted", "", nil, &longAgo); err != nil {
		t.Fatal(err)
	}
	shelved := session("shelved")
	end(shelved, domain.RunInterrupted, "server restarted")
	for _, at := range []*time.Time{&now, nil} {
		if _, err := e.db.SetRunArchived(ctx, shelved.ID, at); err != nil {
			t.Fatal(err)
		}
	}

	items := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})
	for run, want := range map[domain.RunID]string{
		bare.ID:   "Ended by a server restart before it finished · open it to see where it stopped",
		work.ID:   "Ended by a server restart with unmerged work on cloudfield/work · open it to continue from the branch",
		failed.ID: "Ended: Agent exited with code 2: boom before it finished · open it to see where it stopped",
	} {
		if it := items[run]; it.Kind != protocol.AttentionKindEnded || it.Reason != want || it.Since == "" {
			t.Errorf("item = %+v, want ended %q with when it ended", it, want)
		}
	}
	for what, run := range map[string]domain.RunID{"a session a member opened": opened.ID, "a subsession whose parent is open": child.ID,
		"a session that ended eight days ago": old.ID, "a session a member archived and restored": shelved.ID} {
		if it, ok := items[run]; ok {
			t.Errorf("%s is listed: %+v", what, it)
		}
	}
	// Its parent ended too: nobody else will deal with it.
	if _, err := e.store.FinishRunByMember(ctx, parent.ID, domain.RunAbandoned, "closed", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	if it := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[child.ID]; it.Kind != protocol.AttentionKindEnded {
		t.Errorf("a subsession whose parent ended: %+v, want it listed", it)
	}
}
