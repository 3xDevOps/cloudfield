//go:build kvm

package vm

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// A prepared disk a server without mkfs.xfs built as ext4 keeps serving
// the checkout made over it. Restarted with mkfs.xfs, the server builds
// the next one of the same base as XFS: a session with two checkouts over
// it mounts both, though they share the filesystem's UUID, and clones
// files on them, and the first session boots again on its ext4 disk.
func TestKVMXFSCheckoutDisksBesideAnExt4One(t *testing.T) {
	h := newCheckoutHost(t)
	ctx := t.Context()
	path, bin := os.Getenv("PATH"), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "mkfs.xfs"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
	ws := domain.WorkspaceID("wsfs")
	base := h.workspace(t, ws, 20)
	prefix := fmt.Sprintf("run-vmfs-%x", time.Now().Unix())
	old := prefix + "-old"
	h.session(t, ws, old, base)
	if fs := h.sh(t, old, "stat -f -c %T ."); fs != "ext2/ext3" {
		t.Fatalf("the checkout a server without mkfs.xfs made is on %s, want ext4", fs)
	}
	if code, _, _, err := h.e.exec(ctx, old, []string{"cp", "--reflink=always", "src/0/f0.txt", "clone.txt"}, "/workspace"); err != nil || code == 0 {
		t.Errorf("a clone on an ext4 checkout disk = %d, %v; want it refused", code, err)
	}

	t.Setenv("PATH", path)
	kernel, err := h.e.cfg.Images.Kernel()
	if err != nil {
		t.Fatal(err)
	}
	if h.e.cfg.Images, err = vmimage.Open(filepath.Join(h.e.cfg.DataDir, "vm", "images"), kernel, nil, disk.NewLedger(nil, -1, 0)); err != nil {
		t.Fatal(err)
	}
	if err = h.git.Close(); err != nil {
		t.Fatal(err)
	}
	if h.git, err = h.newGit(); err != nil {
		t.Fatal(err)
	}
	key := prefix + "-new"
	run := domain.RunID(key)
	t.Cleanup(func() { _ = h.git.RemoveRunHistory(context.Background(), run) })
	t.Cleanup(func() { _ = h.e.destroy(context.Background(), key) })
	checkout := func(id domain.RunID, task string) string {
		t.Helper()
		dir, _, createErr := h.git.CreateRunCheckoutAt(ctx, ws, id, base, "main", domain.DefaultBranchPrefix, task, "", false)
		if createErr != nil {
			t.Fatal(createErr)
		}
		return dir
	}
	spec := runtime.Spec{
		Image: cmp.Or(os.Getenv("CLOUDFIELD_TEST_IMAGE"), checkoutImage), CreationKey: key, TTY: true, User: "1000:1000",
		Command: []string{"/bin/sh", "-c", "exec sleep infinity"},
		Env:     map[string]string{"CLOUDFIELD_RUN_ID": key, "HOME": "/home/cloudfield"}, CPULimit: 1, MemoryLimitBytes: 1 << 30,
		WorktreeHostPath: checkout(run, "a task"), WorktreeMountPath: domain.PrimaryRepoPath, WorkingDir: domain.PrimaryRepoPath,
		ExtraWorktrees: []runtime.Mount{{HostPath: checkout(domain.RepoKey(run, 1), "another task"), ContainerPath: domain.ExtraReposRoot + "/same"}},
	}
	if _, err = h.e.create(ctx, key, spec, options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	if err = h.e.start(ctx, key); err != nil {
		t.Fatal(err)
	}
	prepared := filepath.Join(h.e.cfg.DataDir, "vm", "images", "prepared", "checkout-"+string(ws)+"-"+base+"-1000-1000")
	for _, d := range []string{prepared, prepared + ".xfs"} {
		if _, statErr := os.Stat(filepath.Join(d, "disk.raw")); statErr != nil {
			t.Errorf("the prepared disk %s: %v", filepath.Base(d), statErr)
		}
	}
	for _, dir := range []string{"/workspace", "/repos/same"} {
		if fs := h.sh(t, key, "cd "+dir+" && stat -f -c %T . && cp --reflink=always src/0/f0.txt clone.txt && cmp src/0/f0.txt clone.txt && echo cloned"); fs != "xfs\ncloned" {
			t.Errorf("the checkout at %s: %q, want it on xfs and a clone of a file", dir, fs)
		}
	}

	if err = h.e.destroy(ctx, old); err != nil {
		t.Fatal(err)
	}
	h.boot(t, old, filepath.Join(h.e.cfg.DataDir, "checkouts", old), "1000:1000")
	if got := h.sh(t, old, "stat -f -c %T . && git status --porcelain --untracked-files=no"); got != "ext2/ext3" {
		t.Errorf("the session booted again on its ext4 checkout disk: %q", got)
	}
}
