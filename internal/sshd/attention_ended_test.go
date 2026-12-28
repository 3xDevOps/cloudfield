package sshd

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestAttentionOnlySurfacesAnEndedSessionForABlockedStart(t *testing.T) {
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
	// A subsession its carried parent kept from starting is the person's.
	refusal := domain.CarriedParentReasonPrefix + " and it cannot right now: a repository uses Git LFS. Fix that, or start a new session."
	reserved, _, err = e.db.ReserveChild(ctx, &domain.ChildReservation{
		ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: e.ws.ID,
		OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "claude", Mode: domain.LaunchACP, Task: "refused",
		IdempotencyKey: "refused", RequestHash: "refused",
	})
	if err != nil {
		t.Fatal(err)
	}
	refused := session("refused")
	refused.ID = reserved.RunID
	end(refused, domain.RunFailed, "provisioning: "+refusal)

	items := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})
	if it := items[refused.ID]; len(items) != 1 || it.Kind != protocol.AttentionKindBlocked || it.Reason != refusal || it.Since == "" {
		t.Fatalf("items = %+v, want only the blocked start", items)
	}
	if _, err := e.store.ClearRunFinishUnopened(ctx, refused.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.FinishRunByMember(ctx, parent.ID, domain.RunAbandoned, "closed", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	if got := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{}); len(got) != 0 {
		t.Errorf("interrupted sessions or opened refusal still listed: %+v", got)
	}
}
