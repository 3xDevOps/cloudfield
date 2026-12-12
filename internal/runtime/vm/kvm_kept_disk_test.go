//go:build kvm

package vm

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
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

	final, err := h.git.CommitAll(t.Context(), run, "aether: a task", keptMember, nil)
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

	_, commitErr := h.git.CommitAll(t.Context(), run, "aether: a task", keptMember, nil)
	if commitErr == nil {
		t.Fatal("final commit over a nested repository with no commit = nil, want its error")
	}
	marker := filepath.Join(filepath.Dir(h.repos), "checkouts", key+".diffsnap", "commit-refused")
	if got, err := os.ReadFile(marker); err != nil || string(got) != commitErr.Error() {
		t.Fatalf("%s holds %q, %v; want the commit's error %q", marker, got, err, commitErr)
	}
	if err := h.e.destroy(t.Context(), key); err != nil {
		t.Fatal(err)
	}

	err := h.git.RemoveRunCheckout(t.Context(), run)
	h.assertDiskKept(t, key, err)
	if !strings.Contains(err.Error(), commitErr.Error()) {
		t.Fatalf("RemoveRunCheckout = %v, want the commit's error %q", err, commitErr)
	}
}

// TestKVMAStashKeepsTheCheckoutDisk ends a session whose agent stashed its
// work: the final commit carries nothing of it, the guest's check finds the
// stash, and the removal keeps the disk and names it.
func TestKVMAStashKeepsTheCheckoutDisk(t *testing.T) {
	h, key, run := keptSession(t, "stash")
	h.sh(t, key, "echo parked > parked.txt && git add parked.txt && git -c user.name=Agent -c user.email=agent@localhost stash -q")
	h.finish(t, key)

	if _, err := h.git.CommitAll(t.Context(), run, "aether: a task", keptMember, nil); err != nil {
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
