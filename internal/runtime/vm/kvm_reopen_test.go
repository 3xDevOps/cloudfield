//go:build kvm

package vm

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// TestKVMAReopenedSessionBootsAtItsBranchTip ends a session whose work is
// published, removes its VM and checkout disk, moves the base branch on and
// reopens it: the new disk is cut over the base branch's head, the branch is
// at the session's tip before the setup script runs, and Changes still count
// from the fork point.
func TestKVMAReopenedSessionBootsAtItsBranchTip(t *testing.T) {
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wsreopen")
	base := h.workspace(t, ws, 10)
	key := fmt.Sprintf("run-vmreo-%x", time.Now().Unix())
	run := domain.RunID(key)
	ctx := t.Context()
	h.session(t, ws, key, base)
	branch := h.sh(t, key, "git symbolic-ref --short HEAD")
	h.sh(t, key, "echo work > work.txt && git add -A && git -c user.name=Agent -c user.email=agent@localhost commit -qm work")
	tip := h.sh(t, key, "git rev-parse HEAD")
	repo := filepath.Join(h.repos, string(ws)+".git")
	for deadline := time.Now().Add(30 * time.Second); hostGit(t, repo, "rev-parse", "refs/heads/"+branch) != tip; time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("branch %s never reached the session's commit %s", branch, tip)
		}
	}
	if _, err := h.git.CommitAll(ctx, run, "cloudfield: a task", domain.GitIdentity{Name: "Member", Email: "member@localhost"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := h.e.destroy(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err := h.git.RemoveRunCheckout(ctx, run); err != nil {
		t.Fatal(err)
	}
	upstream := t.TempDir()
	hostGit(t, h.repos, "clone", "--quiet", repo, upstream)
	if err := os.WriteFile(filepath.Join(upstream, "upstream.txt"), []byte("upstream\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hostGit(t, upstream, "add", "-A")
	hostGit(t, upstream, "commit", "--quiet", "-m", "upstream")
	hostGit(t, upstream, "push", "--quiet", "origin", "HEAD:main")
	head := hostGit(t, upstream, "rev-parse", "HEAD")

	reopened, err := h.git.ReopenRunCheckout(ctx, &domain.Run{ID: run, WorkspaceID: ws, Branch: branch, BaseBranch: "main", BaseCommit: base}, nil, false)
	if err != nil || len(reopened) != 1 || reopened[0].How != gitengine.ReopenAtTip || reopened[0].At != tip {
		t.Fatalf("ReopenRunCheckout = %+v, %v; want the tip %s", reopened, err, tip)
	}
	checkout := filepath.Join(filepath.Dir(h.repos), "checkouts", key)
	spec := runtime.Spec{
		Image: cmp.Or(os.Getenv("AETHER_TEST_IMAGE"), checkoutImage), CreationKey: key, TTY: true, User: "1000:1000",
		Command:     []string{"/bin/sh", "-c", "exec sleep infinity"},
		SetupScript: "git -C /workspace rev-parse HEAD > /workspace/.git/setup-head",
		Env:         map[string]string{"AETHER_RUN_ID": key, "HOME": "/home/aether"}, CPULimit: 2, MemoryLimitBytes: 1 << 30,
		WorktreeHostPath: checkout, WorktreeMountPath: "/workspace", WorkingDir: "/workspace",
	}
	if _, err = h.e.create(ctx, key, spec, options{}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(filepath.Dir(h.repos), "vm", "images", "prepared", "checkout-"+string(ws)+"-"+head+"-1000-1000", "disk.raw")); err != nil {
		t.Errorf("the new disk is not cut over the base branch's head %s: %v", head, err)
	}
	if err = h.e.start(ctx, key); err != nil {
		t.Fatal(err)
	}
	if got := h.sh(t, key, "cat .git/setup-head"); got != tip {
		t.Errorf("the setup script ran at %s, want the tip %s", got, tip)
	}
	if got := h.sh(t, key, "git symbolic-ref --short HEAD; git rev-parse HEAD; git config cloudfield.base"); got != branch+"\n"+tip+"\n"+base {
		t.Errorf("the checkout is %q, want %s at %s over the fork point %s", got, branch, tip, base)
	}
	if err = h.git.StartDiffWatch(ctx, ws, run); err != nil {
		t.Fatal(err)
	}
	patch, err := h.git.RunPatch(ctx, run, gitengine.PatchRequest{})
	if err != nil || !strings.Contains(patch.Text, "+++ b/work.txt") || strings.Contains(patch.Text, "upstream.txt") {
		t.Fatalf("Changes after the reopen = %+v, %v; want the session's work from the fork point", patch, err)
	}
	if out, err := exec.Command("git", "-C", repo, "rev-parse", "refs/heads/"+branch).Output(); err != nil || strings.TrimSpace(string(out)) != tip {
		t.Errorf("the branch moved to %s, %v", out, err)
	}
}
