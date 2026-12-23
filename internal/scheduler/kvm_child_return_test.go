//go:build kvm

package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// TestKVMSavedSubsessionEndsAndOpensAgain returns a subsession in a real VM.
// A commit no branch has keeps it, its VM running on. Once the commit is
// published, the last proof is made through the guest while the session's
// processes are frozen, and the VM goes. A file git ignores keeps the disk
// of its checkout through every cleanup. Its parent's message then builds a
// new VM on that disk, on the same conversation. A setup script that writes
// over the file and fails, and one that then succeeds, do not change it.
func TestKVMSavedSubsessionEndsAndOpensAgain(t *testing.T) {
	e, vms := kvmGitEnv(t, func(*vm.Config) {}, func(cfg *Config) { cfg.sleepAnyAgent = true })
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	parent := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "lead", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning, Branch: "lead"}
	if err := e.db.CreateRun(ctx, parent); err != nil {
		t.Fatal(err)
	}
	child, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	vmOf := func() runtime.ID {
		t.Helper()
		sc, readErr := e.sched.readSidecar(child.ID)
		if readErr != nil {
			t.Fatal(readErr)
		}
		return runtime.ID(sc.ContainerID)
	}
	cid := vmOf()
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
		defer ccancel()
		_ = vms.Destroy(cctx, cid)
	})
	waitItems(t, e.sched, child.ID, "the task's turn", turnEnded("end_turn", 1))
	if _, _, err = e.db.ReserveChild(ctx, &domain.ChildReservation{RunID: child.ID, ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID),
		WorkspaceID: e.ws.ID, OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "claude", Mode: domain.LaunchACP, Purpose: "review", Task: "review",
		IdempotencyKey: "review", RequestHash: "review"}); err != nil {
		t.Fatal(err)
	}
	if err = e.db.SetChildState(ctx, child.ID, domain.ChildStarted, "", domain.ChildQueued); err != nil {
		t.Fatal(err)
	}
	said, _ := kvmTurn(t, e, child.ID, 2, "run: cd /workspace && echo notes > notes.txt && echo secret.env > .gitignore && echo 'by hand' > secret.env && git add notes.txt .gitignore && git -c user.name=a -c user.email=a@example.com commit -qm notes && git rev-parse HEAD")
	report := &store.CoordReport{WorkspaceID: e.ws.ID, RunID: child.ID, Outcome: store.CoordOutcomeSuccess, Summary: "done", IdempotencyKey: "done"}
	if err = e.db.AppendCoordReport(ctx, report); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.FinishReported(ctx, child.ID, report.ID, domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the reported success", func() bool {
		r, readErr := e.db.GetRun(ctx, child.ID)
		return readErr == nil && r.Activity == domain.ActivityFinished
	})

	var kept *domain.KeptOpenError
	asked := func([]domain.SavedCheckout) error { return nil }
	if err = e.sched.ReturnToParent(ctx, child.ID, parent.ID, report.ID, false, asked); !errors.As(err, &kept) || !strings.Contains(kept.Reason, "on neither branch") {
		t.Fatalf("return with an unpublished commit = %v, want it kept", err)
	}
	if code, out, _, execErr := vms.Exec(ctx, cid, []string{"cat", "/workspace/notes.txt"}, ""); execErr != nil || code != 0 || strings.TrimSpace(out) != "notes" {
		t.Fatalf("the kept subsession's VM answers %d %q, %v", code, out, execErr)
	}
	head, err := e.cfg.Git.PublishRunBranch(ctx, child.ID)
	if err != nil || !strings.Contains(said, head) {
		t.Fatalf("published %q, %v; the session committed %q", head, err, said)
	}

	before, err := e.db.GetRun(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	var frozen []bool
	err = e.sched.ReturnToParent(ctx, child.ID, parent.ID, report.ID, false, func(saved []domain.SavedCheckout) error {
		info, inspectErr := vms.Inspect(ctx, cid)
		frozen = append(frozen, info.Paused)
		if len(saved) != 1 || saved[0].Commit != head || len(saved[0].Ignored) != 1 || saved[0].Ignored[0] != "secret.env" {
			return fmt.Errorf("proven as %+v", saved)
		}
		return inspectErr
	})
	if err != nil || len(frozen) != 2 || frozen[0] || !frozen[1] {
		t.Fatalf("return = %v, asked with the session frozen %v; want false, then true", err, frozen)
	}
	waitFor(t, "the VM gone", func() bool {
		_, inspectErr := vms.Inspect(ctx, cid)
		return errors.Is(inspectErr, runtime.ErrNotFound)
	})
	waitFor(t, "the end recorded", func() bool {
		r, readErr := e.db.GetRun(ctx, child.ID)
		return readErr == nil && r.Status == domain.RunCompleted && r.SandboxReleasedAt != nil
	})

	waitFor(t, "the checkout recorded as kept", func() bool {
		rows, readErr := e.db.ListPublishRefusals(ctx, child.ID)
		return readErr == nil && len(rows) == 1 && rows[0].Outcome == domain.PublishCheckoutKept && rows[0].Failure == domain.KeptIgnored+`"secret.env"`
	})
	if err = e.cfg.Git.RemoveRunCheckout(ctx, child.ID); err == nil {
		t.Fatal("a later cleanup removed the kept disk")
	}
	setup := func(script string) {
		t.Helper()
		if setErr := e.db.SetWorkspaceEnvironment(ctx, e.ws.ID, domain.WorkspaceEnvironment{SetupPolicy: domain.SetupPolicy{Script: script}}); setErr != nil {
			t.Fatal(setErr)
		}
	}
	setup("test ! -e secret.env || exit 4; echo fresh > secret.env; exit 3")
	if _, err = e.db.AppendResumeMessage(ctx, &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: parent.ID, ToRun: child.ID, Kind: store.RunMessageKindMessage,
		Body: "go on", IdempotencyKey: "go-on"}, 16); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the subsession open again", func() bool {
		_, resumeErr := e.sched.ResumeSession(ctx, child.ID, e.member.ID, ResumeOptions{ForParent: parent.ID})
		return resumeErr == nil
	})
	waitFor(t, "the failed setup", func() bool { return strings.Contains(e.sched.Sandbox(child.ID).Error, "exit status 3") })
	if ignored, readErr := e.cfg.Git.(*gitengine.Engine).IgnoredKept(child.ID); readErr != nil || len(ignored) != 1 {
		t.Fatalf("after the failed setup the checkout is kept for %q, %v", ignored, readErr)
	}
	if err = e.cfg.Git.RemoveRunCheckout(ctx, child.ID); err == nil {
		t.Fatal("a cleanup after the failed setup removed the kept disk")
	}
	setup("test ! -e secret.env || exit 4; echo fresh > secret.env; touch .git/info/installed")
	if err = e.sched.Resume(ctx, child.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "its new VM", func() bool {
		sc, readErr := e.sched.readSidecar(child.ID)
		return readErr == nil && sc.ContainerID != "" && sc.Starting == nil
	})
	cid = vmOf()
	e.opened(t, child.ID)
	if again, _ := kvmTurn(t, e, child.ID, 3, "run: cd /workspace && git rev-parse HEAD && cat notes.txt secret.env && ls .git/info/installed"); !strings.Contains(again, head) || !strings.Contains(again, "notes") ||
		!strings.Contains(again, "by hand") || strings.Contains(again, "fresh") || !strings.Contains(again, ".git/info/installed") {
		t.Fatalf("the new VM's checkout says %q, want commit %s with its files, past the setup script", again, head)
	}
	if after, readErr := e.db.GetRun(ctx, child.ID); readErr != nil || after.HarnessSessionID != before.HarnessSessionID {
		t.Fatalf("opened again on conversation %q, %v; want %q", after.HarnessSessionID, readErr, before.HarnessSessionID)
	}
}
