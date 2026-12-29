//go:build kvm

package vm

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// TestKVMASpareCheckoutGetsItsBranchAtTheClaim boots a VM on a spare
// session's checkout. What is committed in it is published where no fetch
// sees it. The claim makes the branch a launch of the task gets at that
// commit, the checkout in the VM is renamed as the scheduler renames it,
// and the next commit is published under the new name.
func TestKVMASpareCheckoutGetsItsBranchAtTheClaim(t *testing.T) {
	h := newCheckoutHost(t)
	ctx := t.Context()
	const ws = domain.WorkspaceID("wssparebranch")
	base := h.workspace(t, ws, 3)
	repo, err := h.git.InitWorkspaceRepo(ctx, ws)
	if err != nil {
		t.Fatal(err)
	}
	key := fmt.Sprintf("run-sparebr%x", time.Now().Unix())
	run := domain.RunID(key)
	t.Cleanup(func() { _ = h.e.destroy(context.Background(), key) })
	t.Cleanup(func() { _ = h.git.RemoveRunHistory(context.Background(), run) })
	offered := func() string {
		t.Helper()
		return hostGit(t, filepath.Dir(repo), "ls-remote", repo)
	}
	reaches := func(ref, commit string) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			out, _ := exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", ref).Output()
			if strings.TrimSpace(string(out)) == commit {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s never reached the VM's commit %s; it is at %q", ref, commit, strings.TrimSpace(string(out)))
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	before := offered()

	checkout, made, err := h.git.CreateSpareCheckoutAt(ctx, ws, run, base, "main", domain.DefaultBranchPrefix, "", false)
	if err != nil {
		t.Fatal(err)
	}
	h.boot(t, key, checkout, "1000:1000")
	if err = h.git.StartDiffWatch(ctx, ws, run); err != nil {
		t.Fatal(err)
	}
	if on := h.sh(t, key, "git symbolic-ref --short HEAD"); on != made {
		t.Fatalf("the spare's checkout is on %q, want %q", on, made)
	}
	h.sh(t, key, "echo hook > hook.txt && git add -A && git -c user.name=Hook -c user.email=hook@localhost commit -qm 'a hook commit'")
	hook := h.sh(t, key, "git rev-parse HEAD")
	reaches("refs/cloudfield/spare/"+key, hook)
	if got := offered(); got != before {
		t.Fatalf("a fetch is offered, after the spare published:\n%s\nwant what it was offered before:\n%s", got, before)
	}

	branch, err := h.git.NameRunBranch(ctx, run, domain.DefaultBranchPrefix, "Fix login bug", "")
	if err != nil {
		t.Fatal(err)
	}
	if want := "cloudfield/fix-login-bug"; branch != want {
		t.Fatalf("the claimed branch = %q, want %q", branch, want)
	}
	reaches("refs/heads/"+branch, hook)
	if code, out, errOut, execErr := h.e.exec(ctx, key, []string{"git", "branch", "-m", made, branch}, "/workspace"); execErr != nil || code != 0 {
		t.Fatalf("git branch -m in the VM: %d %v: %s%s", code, execErr, out, errOut)
	}
	h.sh(t, key, "echo task > task.txt && git add -A && git -c user.name=Agent -c user.email=agent@localhost commit -qm 'the task'")
	work := h.sh(t, key, "git rev-parse HEAD")
	reaches("refs/heads/"+branch, work)
	if on := h.sh(t, key, "git symbolic-ref --short HEAD"); on != branch {
		t.Fatalf("the claimed session's checkout is on %q, want %q", on, branch)
	}
	got := offered()
	if !strings.Contains(got, work+"\trefs/heads/"+branch) {
		t.Fatalf("a fetch is offered, after the claim:\n%s\nwant %s at %s", got, branch, work)
	}
	for line := range strings.SplitSeq(got, "\n") {
		if strings.Contains(line, "refs/cloudfield") || strings.HasSuffix(line, "\trefs/heads/"+made) {
			t.Fatalf("a fetch is offered the spare's own ref %q", line)
		}
	}
	if refs := hostGit(t, repo, "for-each-ref", "refs/cloudfield/spare"); refs != "" {
		t.Fatalf("the spare's ref outlived the claim:\n%s", refs)
	}
}
