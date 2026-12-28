//go:build kvm

package vm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"google.golang.org/grpc/codes"
)

// A session on an XFS checkout disk makes working copies that carry its
// ignored files and cost the host's disk next to nothing each. A copy's
// write stays its own; remove keeps its commits in the checkout, its
// stash and its tag included, and the end's collect commits a copy left
// in place and keeps its branch too.
func TestKVMWorkingCopiesShareTheCheckoutDisk(t *testing.T) {
	h := newCheckoutHost(t)
	ctx := t.Context()
	ws := domain.WorkspaceID("wscopies")
	base := h.workspace(t, ws, 20)
	key := fmt.Sprintf("run-vmcp-%x", time.Now().Unix())
	h.session(t, ws, key, base)
	rt, id := &Runtime{vms: h.e}, runtime.ID(idPrefix+key)
	if can, err := rt.CanCopy(ctx, id); err != nil || !can {
		t.Fatalf("CanCopy = %t, %v on an XFS checkout disk", can, err)
	}
	branch := h.sh(t, key, "git symbolic-ref --short HEAD")
	h.sh(t, key, "echo node_modules/ > .gitignore && git add .gitignore && git -c user.name=Agent -c user.email=agent@localhost commit -qm ignore && "+
		"mkdir node_modules && head -c 200M /dev/urandom > node_modules/big && sync")
	hostDisk := filepath.Join(h.e.cfg.DataDir, "checkouts", key, "disk.qcow2")
	blocks := func() int64 {
		h.sh(t, key, "sync")
		info, err := os.Stat(hostDisk)
		if err != nil {
			t.Fatal(err)
		}
		return info.Sys().(*syscall.Stat_t).Blocks * 512
	}
	for _, name := range []string{"a", "b", "c"} {
		before := blocks()
		c, err := rt.AddCopy(ctx, id, name, "")
		if err != nil {
			t.Fatal(err)
		}
		if c.Path != "/workspace-copies/"+name || c.Branch != branch+"-"+name {
			t.Fatalf("copy %s is %+v", name, c)
		}
		if grew := blocks() - before; grew > 60<<20 {
			t.Errorf("copy %s grew the checkout disk by %d MiB", name, grew>>20)
		}
	}
	if got := h.sh(t, key, "cmp node_modules/big /workspace-copies/a/node_modules/big && echo same; "+
		"echo copy >> /workspace-copies/a/src/0/f0.txt; cat src/0/f0.txt"); got != "same\nfile 0" {
		t.Errorf("the copy's ignored file and a write to it: %q", got)
	}
	const agent = "git -c user.name=Agent -c user.email=agent@localhost"
	h.sh(t, key, "cd /workspace-copies/a && "+agent+" commit -qam 'copy work'")
	made := h.sh(t, key, "git -C /workspace-copies/a rev-parse HEAD")
	h.sh(t, key, "cd /workspace-copies/a && echo stashed >> src/1/f1.txt && "+agent+" stash -q && "+
		agent+" commit -q --allow-empty -m tagged && git tag v-copy && git reset -q --hard HEAD~1")
	stash := h.sh(t, key, "git -C /workspace-copies/a rev-parse refs/stash")
	tagged := h.sh(t, key, "git -C /workspace-copies/a rev-parse v-copy")
	kept, err := rt.RemoveCopy(ctx, id, "a", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []guest.KeptBranch{
		{Branch: branch + "-a", Ref: "refs/heads/" + branch + "-a", Commit: made},
		{Branch: "stash/0", Ref: "refs/cloudfield/copies/a/stash/0", Commit: stash},
		{Branch: "tags/v-copy", Ref: "refs/cloudfield/copies/a/tags/v-copy", Commit: tagged},
	} {
		if !slices.Contains(kept, want) || h.sh(t, key, "git rev-parse "+want.Ref) != want.Commit {
			t.Errorf("remove kept %+v, want %+v among them", kept, want)
		}
	}
	h.sh(t, key, "echo draft > /workspace-copies/b/draft.txt")
	if err = h.git.CollectCopies(ctx, domain.RunID(key), "wip: a task", domain.GitIdentity{Name: "Member", Email: "member@localhost"}); err != nil {
		t.Fatal(err)
	}
	if got := h.sh(t, key, "git log -1 --format='%s %an' "+branch+"-b -- draft.txt"); got != "wip: a task Member" {
		t.Errorf("the collect left %s-b at %q", branch, got)
	}
	copies, err := rt.ListCopies(ctx, id)
	if err != nil || len(copies) != 2 || copies[0].Uncommitted || copies[0].OwnBytes > 1<<20 {
		t.Errorf("the copies left are %+v: %v", copies, err)
	}
	// A venv's python finds its own copy's prefix at the copy's path.
	if h.sh(t, key, "python3 -m venv --without-pip .venv >/dev/null 2>&1 && echo made || true") == "made" {
		if _, err = rt.AddCopy(ctx, id, "py", ""); err != nil {
			t.Fatal(err)
		}
		if got := h.sh(t, key, "/workspace-copies/py/.venv/bin/python -c 'import sys; print(sys.prefix)'"); got != "/workspace-copies/py/.venv" {
			t.Errorf("the copy's venv runs with prefix %q", got)
		}
	}
}

// A checkout disk an older server made as ext4 cannot clone: the copy is
// refused, in the words the agent reads, and nothing is left of it.
func TestKVMAnExt4CheckoutRefusesWorkingCopies(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "mkfs.xfs"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	h := newCheckoutHost(t)
	ctx := t.Context()
	ws := domain.WorkspaceID("wscopies4")
	base := h.workspace(t, ws, 20)
	key := fmt.Sprintf("run-vmcp4-%x", time.Now().Unix())
	h.session(t, ws, key, base)
	if fs := h.sh(t, key, "stat -f -c %T ."); fs != "ext2/ext3" {
		t.Fatalf("the checkout a server without mkfs.xfs made is on %s, want ext4", fs)
	}
	rt, id := &Runtime{vms: h.e}, runtime.ID(idPrefix+key)
	if can, err := rt.CanCopy(ctx, id); err != nil || can {
		t.Fatalf("CanCopy = %t, %v on an ext4 checkout disk", can, err)
	}
	_, err := rt.AddCopy(ctx, id, "a", "")
	var refused *guest.CopyRefusal
	if !errors.As(err, &refused) || refused.Code != codes.FailedPrecondition ||
		refused.Message != "this session's checkout disk cannot make cheap copies (it was made before working copies existed); a new session's can" {
		t.Fatalf("AddCopy on ext4 = %v", err)
	}
	if got := h.sh(t, key, "ls -d /workspace-copies 2>/dev/null || echo none"); got != "none" {
		t.Errorf("the refusal left %q", got)
	}
	if copies, err := rt.ListCopies(ctx, id); err != nil || len(copies) != 0 {
		t.Errorf("an ext4 checkout lists %+v: %v", copies, err)
	}
}
