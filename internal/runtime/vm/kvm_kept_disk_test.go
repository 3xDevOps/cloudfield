//go:build kvm

package vm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// keptSession is a session VM on a small workspace whose main process has
// exited and whose diff watch has ended, as finalize leaves it before its
// commit.
func keptSession(t *testing.T, name string) (h *checkoutHost, key string, run domain.RunID) {
	t.Helper()
	h = newCheckoutHost(t)
	ws := domain.WorkspaceID("wskept" + name)
	base := h.workspace(t, ws, 20)
	key = fmt.Sprintf("run-vm%s-%x", name, time.Now().Unix())
	h.session(t, ws, key, base)
	return h, key, domain.RunID(key)
}

// finish stops key's main process and its diff watch, as finalize does.
func (h *checkoutHost) finish(t *testing.T, key string) {
	t.Helper()
	if err := h.e.stop(t.Context(), key, time.Second); err != nil {
		t.Fatal(err)
	}
	h.git.StopDiffWatch(domain.RunID(key))
}

// assertDiskKept fails unless removal kept the checkout disk on the host.
func (h *checkoutHost) assertDiskKept(t *testing.T, key string, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "which holds work its branch lacks") {
		t.Fatalf("RemoveRunCheckout = %v, want the disk kept", err)
	}
	disk := filepath.Join(filepath.Dir(h.repos), "checkouts", key, "disk.qcow2")
	if _, statErr := os.Stat(disk); statErr != nil {
		t.Fatalf("the checkout disk is gone: %v", statErr)
	}
}

var keptMember = domain.GitIdentity{Name: "Member", Email: "member@localhost"}

func TestKVMRemovalKeepsADiskWhosePublishFailed(t *testing.T) {
	h, key, run := keptSession(t, "pubfail")
	h.sh(t, key, "echo agent > agent.txt && git add -A && git -c user.name=Agent -c user.email=agent@localhost commit -qm 'agent work'")
	h.sh(t, key, "echo last > last.txt")
	h.finish(t, key)

	final, err := h.git.CommitAll(t.Context(), run, "cloudfield: a task", keptMember, nil)
	if err != nil || final == "" {
		t.Fatalf("final commit = %q, %v", final, err)
	}
	spent, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = h.git.PublishRunBranch(spent, run); err == nil {
		t.Fatal("publish with a spent context = nil, want its error")
	}
	if err = h.e.destroy(t.Context(), key); err != nil {
		t.Fatal(err)
	}

	err = h.git.RemoveRunCheckout(t.Context(), run)
	h.assertDiskKept(t, key, err)
	if !strings.Contains(err.Error(), final) {
		t.Fatalf("RemoveRunCheckout = %v, want it to name the final commit %s", err, final)
	}
}

func TestKVMRemovalKeepsADiskWhoseFinalCommitFailed(t *testing.T) {
	h, key, run := keptSession(t, "comfail")
	// git add -A refuses a nested repository with no commit, so the
	// server's commit of the checkout fails.
	h.sh(t, key, "echo work > work.txt && mkdir nested && git -C nested init -q && echo x > nested/x.txt")
	h.finish(t, key)

	_, commitErr := h.git.CommitAll(t.Context(), run, "cloudfield: a task", keptMember, nil)
	if commitErr == nil {
		t.Fatal("final commit over a nested repository with no commit = nil, want its error")
	}
	marker := filepath.Join(filepath.Dir(h.repos), "checkouts", key+".diffsnap", "commit-refused")
	if got, err := os.ReadFile(marker); err != nil || string(got) != gitengine.ReasonText(commitErr) {
		t.Fatalf("%s holds %q, %v; want the commit's error as a person reads it, %q", marker, got, err, gitengine.ReasonText(commitErr))
	}
	if err := h.e.destroy(t.Context(), key); err != nil {
		t.Fatal(err)
	}

	err := h.git.RemoveRunCheckout(t.Context(), run)
	h.assertDiskKept(t, key, err)
	if !strings.Contains(err.Error(), gitengine.ReasonText(commitErr)) {
		t.Fatalf("RemoveRunCheckout = %v, want the commit's error as a person reads it, %q", err, gitengine.ReasonText(commitErr))
	}
}

// TestKVMAStashKeepsTheCheckoutDisk ends a session whose agent stashed its
// work: the final commit carries nothing of it, the guest's check finds the
// stash, and the removal keeps the disk and names it.
func TestKVMAStashKeepsTheCheckoutDisk(t *testing.T) {
	h, key, run := keptSession(t, "stash")
	h.sh(t, key, "echo parked > parked.txt && git add parked.txt && git -c user.name=Agent -c user.email=agent@localhost stash -q")
	h.finish(t, key)

	if _, err := h.git.CommitAll(t.Context(), run, "cloudfield: a task", keptMember, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.git.PublishRunBranch(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if err := h.git.CheckUncarried(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if err := h.e.destroy(t.Context(), key); err != nil {
		t.Fatal(err)
	}

	err := h.git.RemoveRunCheckout(t.Context(), run)
	h.assertDiskKept(t, key, err)
	if !strings.Contains(err.Error(), `a stash ("stash@{0}")`) {
		t.Fatalf("RemoveRunCheckout = %v, want it to name the stash", err)
	}
}

// TestKVMAnOldGuestIsBootedAgainForTheCheck ends a session VM booted on the
// helper of an older release, named by CLOUDFIELD_VM_TEST_OLD_SERVER, as a VM
// that ran across an update is: its guest cannot run the check for work a
// commit cannot carry, so the end stops the VM and boots it for capture on
// this server's helper, whose check finds the stash and keeps the disk.
func TestKVMAnOldGuestIsBootedAgainForTheCheck(t *testing.T) {
	old := os.Getenv("CLOUDFIELD_VM_TEST_OLD_SERVER")
	if old == "" {
		t.Skip("set CLOUDFIELD_VM_TEST_OLD_SERVER to a released cloudfield-server from before the check for work a commit cannot carry")
	}
	h := newCheckoutHost(t)
	current := h.e.cfg.Helper
	h.e.cfg.Helper = old
	ws := domain.WorkspaceID("wskeptold")
	base := h.workspace(t, ws, 20)
	key := fmt.Sprintf("run-vmold-%x", time.Now().Unix())
	run, ctx := domain.RunID(key), t.Context()
	h.session(t, ws, key, base)
	h.e.cfg.Helper = current
	h.sh(t, key, "echo parked > parked.txt && git add parked.txt && git -c user.name=Agent -c user.email=agent@localhost stash -q")
	h.git.StopDiffWatch(run)
	if _, err := h.git.CommitAll(ctx, run, "cloudfield: a task", keptMember, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.git.PublishRunBranch(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := h.git.CheckUncarried(ctx, run); !errors.Is(err, guest.ErrGuestCheckOutdated) {
		t.Fatalf("the check in a guest on an older helper = %v, want ErrGuestCheckOutdated", err)
	}
	if err := h.e.stop(ctx, key, time.Second); err != nil {
		t.Fatal(err)
	}
	rt, id := &Runtime{vms: h.e}, runtime.ID(idPrefix+key)
	if err := rt.BootForCapture(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := h.git.CheckUncarried(runtime.ForCapture(ctx), run); err != nil {
		t.Fatalf("the check after a boot on this server's helper = %v", err)
	}
	rt.EndCapture(id)
	if err := h.e.destroy(ctx, key); err != nil {
		t.Fatal(err)
	}
	err := h.git.RemoveRunCheckout(ctx, run)
	h.assertDiskKept(t, key, err)
	if !strings.Contains(err.Error(), `a stash ("stash@{0}")`) {
		t.Fatalf("RemoveRunCheckout = %v, want it to name the stash the second check found", err)
	}
}
