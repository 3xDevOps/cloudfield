package gitengine

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// An ordinary start after a confined sandbox gives a checkout restored
// from its saved image the settings reset a checkout still on disk gets.
func TestARestoredVMCheckoutIsResetLikeAKeptOne(t *testing.T) {
	disks, running := &flatDisks{}, false
	e, key, disk := vmCheckoutOn(t, disks, &running)
	ctx := t.Context()
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	made, err := e.readRunMeta(key)
	if err != nil {
		t.Fatal(err)
	}
	run := domain.Run{ID: key, WorkspaceID: "ws1", Branch: made.Branch, WorkingBranch: made.WorkingBranch, BaseBranch: made.BaseBranch, BaseCommit: made.Base, Harness: "gemini"}
	origins := map[domain.WorkspaceID]string{"ws1": repo}

	reopened, err := e.ReopenRunCheckout(ctx, &run, origins, true, false, "sandbox-1")
	if err != nil || reopened[0].How != ReopenReused {
		t.Fatalf("reopen with the disk there = %+v, %v", reopened, err)
	}
	kept, _, err := e.VMCheckout(key, 1000, 1000)
	if err != nil || kept.Settings == "" || len(kept.ResetToken) != 32 {
		t.Fatalf("kept checkout = %+v, %v; want reset settings and a token", kept, err)
	}

	if err = os.Remove(disk); err != nil {
		t.Fatal(err)
	}
	reopened, err = e.ReopenRunCheckout(ctx, &run, origins, true, false, "sandbox-2")
	if err != nil || reopened[0].How == ReopenReused {
		t.Fatalf("reopen with the disk gone = %+v, %v", reopened, err)
	}
	if err = e.RestoreVMCheckoutDisk(ctx, key, "/raw", "abc", "sandbox-2", run.Harness); err != nil {
		t.Fatal(err)
	}
	restored, _, err := e.VMCheckout(key, 1000, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Settings != kept.Settings || restored.Exclude != kept.Exclude {
		t.Errorf("restored checkout settings %q, exclude %q; want the kept checkout's %q, %q", restored.Settings, restored.Exclude, kept.Settings, kept.Exclude)
	}
	if len(restored.ResetToken) != 32 || restored.ResetToken == kept.ResetToken || restored.ResetAgent != "gemini" || restored.Head != "" {
		t.Errorf("restored checkout = %+v; want a new reset token, the session's agent and no head to install", restored)
	}
	meta, err := e.readRunMeta(key)
	if err != nil || meta.ResetAfter != "sandbox-2" || meta.DiskBase != "parked:abc" {
		t.Errorf("recorded reset after %q, base %q, %v", meta.ResetAfter, meta.DiskBase, err)
	}

	// A start that is not after a confined sandbox restores with no reset.
	if err = e.CheckoutReset(key, guest.Reset{}); err != nil {
		t.Fatal(err)
	}
	if err = e.RestoreVMCheckoutDisk(ctx, key, "/raw", "abc", "", run.Harness); err != nil {
		t.Fatal(err)
	}
	if plain, _, plainErr := e.VMCheckout(key, 1000, 1000); plainErr != nil || plain.Settings != "" {
		t.Errorf("a restore after an ordinary sandbox gives settings %q, %v", plain.Settings, plainErr)
	}
}

// A start that failed keeps a disk it restored from a saved image, so the
// next start does not restore it again; a disk it made new still goes.
func TestAFailedStartKeepsARestoredCheckoutDisk(t *testing.T) {
	disks, running := &flatDisks{}, false
	e, key, disk := vmCheckoutOn(t, disks, &running)
	ctx := t.Context()
	if err := e.DropReopenedCheckout(ctx, Reopened{{Key: key, How: ReopenAtTip, Restored: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(disk); err != nil {
		t.Fatalf("restored disk after a failed start: %v", err)
	}
	if err := e.DropReopenedCheckout(ctx, Reopened{{Key: key, How: ReopenAtTip}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(disk); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("new disk after a failed start: %v", err)
	}
}

// writingDisks is a disk store whose restore leaves a disk at the path.
type writingDisks struct{ flatDisks }

func (d *writingDisks) RestoreCheckoutDisk(ctx context.Context, raw, digest, path string) (string, error) {
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		return "", err
	}
	return d.flatDisks.RestoreCheckoutDisk(ctx, raw, digest, path)
}

// A start that failed after it made a deleted branch again and restored
// the checkout's disk leaves the branch with the disk: the next start
// reuses the disk and makes no branch.
func TestAFailedStartKeepsTheBranchOfARestoredCheckout(t *testing.T) {
	s := newEndedSession(t, "run-vm")
	ctx := t.Context()
	disks := &writingDisks{}
	s.e.cfg.VM = &VM{Disks: disks, Guest: func(context.Context, domain.RunID) (*guest.Git, error) {
		return nil, guest.ErrVMNotRunning
	}}
	runCheckoutGit(t, s.repo, "update-ref", "-d", "refs/heads/"+s.run.Branch)

	first := s.reopen(t)
	if first.How != ReopenRecreated || first.At != s.commit {
		t.Fatalf("reopened %+v, want the branch made again at %s", first, s.commit)
	}
	if err := s.e.RestoreVMCheckoutDisk(ctx, s.run.ID, "/raw", "abc", "", ""); err != nil {
		t.Fatal(err)
	}
	first.Restored = true
	if err := s.e.DropReopenedCheckout(ctx, Reopened{first}); err != nil {
		t.Fatal(err)
	}
	if tip := s.branch(t); tip != s.commit {
		t.Fatalf("after the failed start the workspace's branch is at %q, want %s", tip, s.commit)
	}

	if again := s.reopen(t); again.How != ReopenReused {
		t.Fatalf("the next start reopened %+v, want the restored disk reused", again)
	}
	if tip := s.branch(t); tip != s.commit {
		t.Errorf("after the next start the workspace's branch is at %q, want %s", tip, s.commit)
	}
	if len(disks.restored) != 1 {
		t.Errorf("disk restored %d times, want once: %v", len(disks.restored), disks.restored)
	}

	// A push that moved the branch before the failed start's cleanup stays.
	moved := commitOn(t, s.repo, s.commit, s.run.Branch, "moved.txt")
	if err := s.e.DropReopenedCheckout(ctx, Reopened{first}); err != nil {
		t.Fatal(err)
	}
	if tip := s.branch(t); tip != moved {
		t.Errorf("after cleanup the moved branch is at %q, want %s", tip, moved)
	}
}
