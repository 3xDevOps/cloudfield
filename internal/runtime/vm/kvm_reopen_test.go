//go:build kvm

package vm

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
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

	reopened, err := h.git.ReopenRunCheckout(ctx, &domain.Run{ID: run, WorkspaceID: ws, Branch: branch, BaseBranch: "main", BaseCommit: base}, nil, false, false, "")
	if err != nil || len(reopened) != 1 || reopened[0].How != gitengine.ReopenAtTip || reopened[0].At != tip {
		t.Fatalf("ReopenRunCheckout = %+v, %v; want the tip %s", reopened, err, tip)
	}
	checkout := filepath.Join(filepath.Dir(h.repos), "checkouts", key)
	spec := runtime.Spec{
		Image: cmp.Or(os.Getenv("CLOUDFIELD_TEST_IMAGE"), checkoutImage), CreationKey: key, TTY: true, User: "1000:1000",
		Command:     []string{"/bin/sh", "-c", "exec sleep infinity"},
		SetupScript: "git -C /workspace rev-parse HEAD > /workspace/.git/setup-head",
		Env:         map[string]string{"CLOUDFIELD_RUN_ID": key, "HOME": "/home/cloudfield"}, CPULimit: 2, MemoryLimitBytes: 1 << 30,
		WorktreeHostPath: checkout, WorktreeMountPath: "/workspace", WorkingDir: "/workspace",
	}
	if _, err = h.e.create(ctx, key, spec, options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(filepath.Dir(h.repos), "vm", "images", "prepared", "checkout-"+string(ws)+"-"+head+"-1000-1000.xfs", "disk.raw")); err != nil {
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

// TestKVMAReopenedSessionBootsEachRepositoryAtItsTip reopens a session with
// an extra repository after both checkouts were removed and both base
// branches moved on: each checkout is at its branch's tip before the setup
// script runs, over its own fork point, and Changes count each one's work
// from there.
func TestKVMAReopenedSessionBootsEachRepositoryAtItsTip(t *testing.T) {
	h := newCheckoutHost(t)
	ctx := t.Context()
	key := fmt.Sprintf("run-vmtwo-%x", time.Now().Unix())
	run := domain.RunID(key)
	repos := []struct {
		ws                domain.WorkspaceID
		key               domain.RunID
		path              string
		base, branch, tip string
	}{{ws: "wsreopenmain", key: run, path: domain.PrimaryRepoPath}, {ws: "wsreopenextra", key: domain.RepoKey(run, 1), path: domain.ExtraReposRoot + "/extra"}}
	t.Cleanup(func() { _ = h.e.destroy(context.Background(), key) })
	t.Cleanup(func() { _ = h.git.RemoveRunHistory(context.Background(), run) })
	checkouts := make([]string, len(repos))
	for i := range repos {
		r := &repos[i]
		r.base = h.workspace(t, r.ws, 10)
		var err error
		if checkouts[i], r.branch, err = h.git.CreateRunCheckoutAt(ctx, r.ws, r.key, r.base, "main", domain.DefaultBranchPrefix, "a task", "", false); err != nil {
			t.Fatal(err)
		}
	}
	boot := func(setup string) {
		t.Helper()
		spec := runtime.Spec{
			Image: cmp.Or(os.Getenv("CLOUDFIELD_TEST_IMAGE"), checkoutImage), CreationKey: key, TTY: true, User: "1000:1000",
			Command: []string{"/bin/sh", "-c", "exec sleep infinity"}, SetupScript: setup,
			Env: map[string]string{"CLOUDFIELD_RUN_ID": key, "HOME": "/home/cloudfield"}, CPULimit: 2, MemoryLimitBytes: 1 << 30,
			WorktreeHostPath: checkouts[0], WorktreeMountPath: repos[0].path, WorkingDir: repos[0].path,
			ExtraWorktrees: []runtime.Mount{{HostPath: checkouts[1], ContainerPath: repos[1].path}},
		}
		if _, err := h.e.create(ctx, key, spec, options{Kind: vmkind.Session}); err != nil {
			t.Fatal(err)
		}
		if err := h.e.start(ctx, key); err != nil {
			t.Fatal(err)
		}
		if err := h.git.StartDiffWatch(ctx, repos[0].ws, run); err != nil {
			t.Fatal(err)
		}
	}
	boot("")
	for i := range repos {
		r := &repos[i]
		h.sh(t, key, fmt.Sprintf("cd %s && echo work > work-%d.txt && git add -A && git -c user.name=Agent -c user.email=agent@localhost commit -qm work", r.path, i))
		r.tip = h.sh(t, key, "git -C "+r.path+" rev-parse HEAD")
		bare := filepath.Join(h.repos, string(r.ws)+".git")
		for deadline := time.Now().Add(30 * time.Second); hostGit(t, bare, "rev-parse", "refs/heads/"+r.branch) != r.tip; time.Sleep(200 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("branch %s never reached the session's commit %s", r.branch, r.tip)
			}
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
	for _, r := range repos {
		upstream := t.TempDir()
		hostGit(t, h.repos, "clone", "--quiet", filepath.Join(h.repos, string(r.ws)+".git"), upstream)
		if err := os.WriteFile(filepath.Join(upstream, "upstream.txt"), []byte("upstream\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		hostGit(t, upstream, "add", "-A")
		hostGit(t, upstream, "commit", "--quiet", "-m", "upstream")
		hostGit(t, upstream, "push", "--quiet", "origin", "HEAD:main")
	}

	reopened, err := h.git.ReopenRunCheckout(ctx, &domain.Run{
		ID: run, WorkspaceID: repos[0].ws, Branch: repos[0].branch, BaseBranch: "main", BaseCommit: repos[0].base,
		Extras: []domain.RunRepo{{WorkspaceID: repos[1].ws, Name: "extra", Path: repos[1].path, Branch: repos[1].branch, BaseBranch: "main", BaseCommit: repos[1].base, Key: repos[1].key}},
	}, nil, false, false, "")
	if err != nil || len(reopened) != len(repos) {
		t.Fatalf("ReopenRunCheckout = %+v, %v; want both repositories", reopened, err)
	}
	for i, c := range reopened {
		if c.Key != repos[i].key || c.How != gitengine.ReopenAtTip || c.At != repos[i].tip {
			t.Fatalf("ReopenRunCheckout reopened %+v, want %s at its tip %s", c, repos[i].key, repos[i].tip)
		}
	}
	boot(`for d in ` + repos[0].path + ` ` + repos[1].path + `; do git -C "$d" rev-parse HEAD > "$d/.git/setup-head"; done`)
	for i, r := range repos {
		if got := h.sh(t, key, "cat "+r.path+"/.git/setup-head"); got != r.tip {
			t.Errorf("the setup script found %s at %s, want the tip %s", r.path, got, r.tip)
		}
		git := "git -C " + r.path
		if got := h.sh(t, key, git+" symbolic-ref --short HEAD; "+git+" rev-parse HEAD; "+git+" config cloudfield.base"); got != r.branch+"\n"+r.tip+"\n"+r.base {
			t.Errorf("%s is %q, want %s at %s over the fork point %s", r.path, got, r.branch, r.tip, r.base)
		}
		patch, patchErr := h.git.RunPatch(ctx, r.key, gitengine.PatchRequest{})
		if patchErr != nil || !strings.Contains(patch.Text, fmt.Sprintf("+++ b/work-%d.txt", i)) || strings.Contains(patch.Text, "upstream.txt") {
			t.Errorf("Changes of %s after the reopen = %+v, %v; want its work from the fork point", r.path, patch, patchErr)
		}
	}
}
