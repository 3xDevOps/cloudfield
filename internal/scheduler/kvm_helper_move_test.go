//go:build kvm

package scheduler

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestKVMHelperHandoff hands a subsession beside its session to another
// member. While it has its place the owner cannot change. The move commits
// and publishes the file it left uncommitted and removes it from the
// session's VM, the owner changes, and the new owner's start gives it a VM
// of its own on that commit, on the home and account it was launched with.
// The session runs on in its VM.
func TestKVMHelperHandoff(t *testing.T) {
	e, vms, parent, child, cid, hid := kvmHelperPair(t)
	recovered(e.sched)
	ctx := t.Context()
	other := addMember(t, e, "Omar", domain.RoleCollaborator)
	kvmSh(t, vms, hid, e.cfg.WorktreeMount, "echo made > before-handoff")
	// The stand-in agent writes no conversation file: one is made for it.
	before, beforeErr := e.db.GetRun(ctx, child.ID)
	if beforeErr != nil || before.HarnessSessionID == "" {
		t.Fatalf("subsession before the move = %+v, %v; want a recorded conversation", before, beforeErr)
	}
	conversation := "~/.claude/projects/-workspace/" + before.HarnessSessionID + ".jsonl"
	kvmSh(t, vms, hid, e.cfg.WorktreeMount, "mkdir -p ~/.claude/projects/-workspace && printf kept > "+conversation)
	if err := e.db.TransferRun(ctx, child.ID, other.ID); !errors.Is(err, store.ErrSharedVM) {
		t.Fatalf("a change of owner before the move = %v, want %v", err, store.ErrSharedVM)
	}

	if err := e.sched.MoveHelperOut(ctx, child.ID); err != nil {
		t.Fatalf("MoveHelperOut: %v", err)
	}
	moved := kvmSlot(t, e, child.ID)
	if moved.State != store.HelperRemoved || moved.Head == "" || moved.Head == child.BaseCommit || moved.LeftBehind {
		t.Fatalf("slot after the move = %+v, want removed at the published commit with nothing left behind", moved)
	}
	if code, _, _, execErr := vms.Exec(ctx, hid, []string{"/bin/true"}, "/"); execErr == nil {
		t.Fatalf("a command in the removed helper ran and exited %d, want it refused", code)
	}
	if err := e.db.TransferRun(ctx, child.ID, other.ID); err != nil {
		t.Fatalf("the change of owner after the move: %v", err)
	}
	row, err := e.db.GetRun(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.HarnessSessionID != before.HarnessSessionID || !e.sched.conversationKept(row, row.HarnessSessionID) {
		t.Fatalf("subsession after the move = %+v; want its conversation still recorded and its files kept", row)
	}
	if row.Status.Terminal() || row.MemberID != other.ID || row.HomeMember() != e.member.ID || row.AccountMember() != e.member.ID {
		t.Fatalf("subsession after the handoff = %+v; want open, owned by %s, on the home and account of %s", row, other.ID, e.member.ID)
	}
	kvmPublished(t, e, row, moved.Head)
	repo, err := e.cfg.Git.(*gitengine.Engine).InitWorkspaceRepo(ctx, e.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := kvmHostGit(t, repo, "show", "refs/heads/"+row.Branch+":before-handoff"); got != "made" {
		t.Fatalf("the published branch holds %q in the file the subsession left uncommitted, want it committed", got)
	}

	// The harness ends the session's VM alone.
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
		defer ccancel()
		if id, findErr := vms.FindByCreationKey(cctx, string(child.ID)); findErr == nil {
			_ = vms.Destroy(cctx, id)
		}
	})
	if err = e.sched.WakeRun(ctx, child.ID, other.ID); err != nil {
		t.Fatalf("the new owner's start after the handoff: %v", err)
	}
	own, err := vms.FindByCreationKey(ctx, string(child.ID))
	if err != nil {
		t.Fatalf("the VM of the subsession's own: %v", err)
	}
	if after := kvmSlot(t, e, child.ID); after.State != store.HelperRemoved || after.Incarnation != moved.Incarnation {
		t.Fatalf("slot after the new start = %+v, want the removed place of %s", after, moved.Incarnation)
	}
	if got, want := kvmSh(t, vms, own, e.cfg.WorktreeMount, "cat before-handoff && git rev-parse HEAD && git status --porcelain"), "made\n"+moved.Head; got != want {
		t.Fatalf("the tree in the subsession's own VM holds %q, want %q", got, want)
	}
	if got := kvmSh(t, vms, own, e.cfg.WorktreeMount, "cat "+conversation); got != "kept" {
		t.Fatalf("the conversation's file in the subsession's own VM holds %q, want what the helper's held", got)
	}
	// The stand-in agent gives every new conversation the same id, so the
	// id alone does not tell a restore from a new one: the notice does.
	waitItems(t, e.sched, child.ID, "the notice of a new sandbox with the conversation restored", func(items []acphost.Item) bool {
		return slices.ContainsFunc(items, func(it acphost.Item) bool {
			return it.Kind == acphost.KindNotice && it.Notice.Title == "New sandbox" && strings.Contains(it.Notice.Description, "The conversation was restored.")
		})
	})
	waitFor(t, "the kept files to go once the start is recorded", func() bool {
		_, statErr := os.Stat(e.sched.keptConversationDir(child.ID))
		return os.IsNotExist(statErr)
	})
	if got, getErr := e.db.GetRun(ctx, child.ID); getErr != nil || got.HarnessSessionID != before.HarnessSessionID {
		t.Fatalf("subsession in its own VM = %+v, %v; want the conversation it had", got, getErr)
	}
	if got, getErr := e.db.GetRun(ctx, parent.ID); getErr != nil || got.Status.Terminal() || got.MemberID != e.member.ID {
		t.Fatalf("session after the handoff = %+v, %v; want open and its owner's", got, getErr)
	}
	// The session's VM answers and holds none of the subsession's files.
	if got := kvmSh(t, vms, cid, e.cfg.WorktreeMount, "test ! -e before-handoff && echo none"); got != "none" {
		t.Fatalf("the session's tree after the handoff: %q, want it without the subsession's file", got)
	}
}
