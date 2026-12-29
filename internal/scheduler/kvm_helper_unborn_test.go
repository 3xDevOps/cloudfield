//go:build kvm

package scheduler

import (
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// kvmBranchHolds waits for the workspace's repository to have file on the
// subsession's branch and returns the branch's commit.
func kvmBranchHolds(t *testing.T, e *testEnv, run *domain.Run, file string) string {
	t.Helper()
	repo, err := e.cfg.Git.(*gitengine.Engine).InitWorkspaceRepo(t.Context(), e.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	ref := "refs/heads/" + run.Branch
	var head string
	waitFor(t, "the subsession's branch to hold "+file, func() bool {
		if exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", ref+":"+file).Run() != nil {
			return false
		}
		head = kvmHostGit(t, repo, "rev-parse", ref)
		return true
	})
	return head
}

// TestKVMHelperPublishesUnbornHead has a subsession beside a
// session whose checkout's HEAD names no commit. A report, a fetch and the
// subsession's end each publish the subsession's branch in the workspace's
// repository, and the session's HEAD is left as it was.
func TestKVMHelperPublishesUnbornHead(t *testing.T) {
	e, vms, _, child, cid, hid := kvmHelperPair(t)
	const git = "git -c safe.directory='*' "
	kvmSh(t, vms, cid, e.cfg.WorktreeMount, git+"symbolic-ref HEAD refs/heads/unborn")

	kvmSh(t, vms, hid, e.cfg.WorktreeMount, "echo made > reported")
	if err := e.sched.FinishReported(t.Context(), child.ID, "report-1", domain.RunCompleted, time.Now().UTC()); err != nil {
		t.Fatalf("report: %v", err)
	}
	reported := kvmBranchHolds(t, e, child, "reported")
	waitFor(t, "the slot to name the published commit", func() bool { return kvmSlot(t, e, child.ID).Head == reported })

	kvmSh(t, vms, hid, e.cfg.WorktreeMount, "echo made > fetched && git add fetched && git -c user.name=Test -c user.email=test@localhost commit -q -m fetched")
	committed := kvmSh(t, vms, hid, e.cfg.WorktreeMount, "git rev-parse HEAD")
	if beside, err := e.sched.PublishHelper(t.Context(), child.ID); err != nil || !beside {
		t.Fatalf("publish for a fetch = %v, %v; want a subsession beside its session, published", beside, err)
	}
	if head := kvmBranchHolds(t, e, child, "fetched"); head != committed {
		t.Fatalf("the fetch published %s, want the tree's commit %s", head, committed)
	}

	kvmSh(t, vms, hid, e.cfg.WorktreeMount, "echo made > ended")
	if err := e.sched.Kill(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatalf("end the subsession: %v", err)
	}
	// Kill can return while the end still runs; the end publishes once the
	// slot is removed.
	ended := kvmBranchHolds(t, e, child, "ended")
	if slot := kvmSlot(t, e, child.ID); slot.State != store.HelperRemoved || slot.Head == "" || slot.Head != ended {
		t.Fatalf("slot after the end = %+v, want removed with the commit the end published, %s", slot, ended)
	}
	if got := kvmSh(t, vms, cid, e.cfg.WorktreeMount, git+"symbolic-ref HEAD && ("+git+"rev-parse --verify --quiet HEAD || echo no commit)"); got != "refs/heads/unborn\nno commit" {
		t.Fatalf("the session's HEAD after the publishes = %q, want refs/heads/unborn with no commit", got)
	}
}

// TestKVMHelperPublishesOnAnOlderGuest boots the session's VM on the helper
// of a server that runs helpers, from before RefreshObjects, named by
// CLOUDFIELD_VM_TEST_OLD_HELPER_SERVER. With the session's HEAD at a commit, a
// subsession's report publishes its branch as before, through the guest's
// read of HEAD.
func TestKVMHelperPublishesOnAnOlderGuest(t *testing.T) {
	old := os.Getenv("CLOUDFIELD_VM_TEST_OLD_HELPER_SERVER")
	if old == "" {
		t.Skip("set CLOUDFIELD_VM_TEST_OLD_HELPER_SERVER to a cloudfield-server that runs helpers, from before RefreshObjects")
	}
	e, vms, parent, child, _, hid := kvmHelperPairOn(t, func(c *vm.Config) { c.Helper = old })
	g, err := vms.Git(t.Context(), parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = g.RefreshObjects(t.Context(), string(parent.ID)); !errors.Is(err, guest.ErrGuestRefreshOutdated) {
		t.Fatalf("RefreshObjects on the older guest = %v, want ErrGuestRefreshOutdated", err)
	}
	kvmSh(t, vms, hid, e.cfg.WorktreeMount, "echo made > reported")
	if err = e.sched.FinishReported(t.Context(), child.ID, "report-1", domain.RunCompleted, time.Now().UTC()); err != nil {
		t.Fatalf("report: %v", err)
	}
	reported := kvmBranchHolds(t, e, child, "reported")
	waitFor(t, "the slot to name the published commit", func() bool { return kvmSlot(t, e, child.ID).Head == reported })
}
