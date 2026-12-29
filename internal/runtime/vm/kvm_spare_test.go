//go:build kvm

package vm

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// TestKVMAPausedSparesCheckoutAdvancesToALaterBase starts a spare session's
// VM at a workspace's base and stops its vCPUs, as a waiting spare's are.
// A commit lands on the base branch, and the test claims the spare as the
// scheduler does: resume, switch the checkout to that commit, name its
// branch. The checkout is then on the named branch at the new commit, the
// workspace's repository has the branch there, and the session's diff
// counts from the new commit and shows only what the session changed.
func TestKVMAPausedSparesCheckoutAdvancesToALaterBase(t *testing.T) {
	h := newCheckoutHost(t)
	const ws, key = domain.WorkspaceID("ws-spare-base"), "run-spare-base"
	base := h.workspace(t, ws, 50)
	repo := filepath.Join(h.repos, string(ws)+".git")
	t.Cleanup(func() { _ = h.e.destroy(context.Background(), key) })
	t.Cleanup(func() { _ = h.git.RemoveRunHistory(context.Background(), key) })
	checkout, made, err := h.git.CreateSpareCheckoutAt(t.Context(), ws, key, base, "main", domain.DefaultBranchPrefix, "", false)
	if err != nil {
		t.Fatal(err)
	}
	h.boot(t, key, checkout, "1000:1000")
	if err = h.git.StartDiffWatch(t.Context(), ws, key); err != nil {
		t.Fatal(err)
	}
	cpu := func() uint64 {
		t.Helper()
		stat, cpuErr := h.e.unitCPU(key)
		if cpuErr != nil {
			t.Fatal(cpuErr)
		}
		return stat.UsageUsec
	}
	running := cpu()
	time.Sleep(10 * time.Second)
	running = cpu() - running
	if err = h.e.halt(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if !h.e.halted(t.Context(), key) {
		t.Fatal("the spare's vCPUs run after the pause")
	}
	paused, pausedAt := cpu(), time.Now()
	clone := t.TempDir()
	hostGit(t, clone, "clone", "--quiet", repo, ".")
	if err = os.WriteFile(filepath.Join(clone, "later.txt"), []byte("landed while the spare waited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hostGit(t, clone, "add", ".")
	hostGit(t, clone, "commit", "--quiet", "-m", "later")
	hostGit(t, clone, "push", "--quiet", "origin", "main")
	later := hostGit(t, repo, "rev-parse", "main")
	time.Sleep(10 * time.Second)
	paused = cpu() - paused
	t.Logf("CPU the VM's unit used in 10 s: %d ms idle with its vCPUs running, %d ms with them stopped", running/1000, paused/1000)
	if paused > running/2 {
		t.Errorf("the paused VM used %d ms of CPU in 10 s, the running one %d ms", paused/1000, running/1000)
	}

	began := time.Now()
	stopped := began.Sub(pausedAt)
	if err = h.e.unhalt(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	resumed := time.Since(began)
	if _, err = h.git.SwitchSpareBase(t.Context(), key, later, "main"); err != nil {
		t.Fatal(err)
	}
	advanced := time.Since(began) - resumed
	branch, err := h.git.NameRunBranch(t.Context(), key, domain.DefaultBranchPrefix, "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	h.sh(t, key, "git branch -m "+made+" "+branch)
	t.Logf("claim of a spare paused for 10 s: resume %s, checkout brought one commit ahead %s, whole claim %s",
		resumed.Round(time.Millisecond), advanced.Round(time.Millisecond), time.Since(began).Round(time.Millisecond))

	guest, err := strconv.ParseInt(h.sh(t, key, "date +%s"), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if behind := time.Now().Unix() - guest; behind < -2 || behind > 2 {
		t.Errorf("the claimed session's clock is %d s behind the host's after its vCPUs were stopped for %s", behind, stopped.Round(time.Second))
	}
	if got := h.sh(t, key, "git rev-parse HEAD && git symbolic-ref --short HEAD && git rev-parse origin/main && cat later.txt && git status --porcelain"); got != later+"\n"+branch+"\n"+later+"\nlanded while the spare waited" {
		t.Fatalf("the claimed checkout is at\n%s\nwant %s on %s with origin/main there, later.txt and nothing changed", got, later, branch)
	}
	if got := hostGit(t, repo, "rev-parse", "refs/heads/"+branch); got != later {
		t.Fatalf("the workspace's repository has %s at %s, want %s", branch, got, later)
	}
	h.sh(t, key, "echo mine > mine.txt")
	for timeout := time.After(time.Minute); ; {
		select {
		case ev := <-h.diffs:
			p := ev.Payload.(events.RunDiffPayload)
			var paths []string
			for _, f := range p.Files {
				paths = append(paths, f.Path)
			}
			if len(paths) == 0 || p.Tree == "" {
				continue
			}
			if p.Base != later || strings.Join(paths, " ") != "mine.txt" {
				t.Fatalf("the session's diff counts %v from %s, want mine.txt alone from %s", paths, p.Base, later)
			}
			return
		case <-timeout:
			t.Fatal("no run.diff with mine.txt")
		}
	}
}

// TestKVMASpareVMPublishesItsCacheOnlyOncePublished boots a VM whose cache
// disk is unpublished, as a spare session's is, has it write to the cache
// and stops it: the member's pool is left as it was. A second such VM whose
// flag was lifted, as a launch's claim lifts it, publishes its cache when it
// stops, and the next session reads what it wrote.
func TestKVMASpareVMPublishesItsCacheOnlyOncePublished(t *testing.T) {
	e := kvmEngine(t)
	src := filepath.Join(e.root, "..", "src-spare")
	if err := os.MkdirAll(filepath.Join(src, "pool"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(src) })
	pool := runtime.Mount{HostPath: filepath.Join(src, "pool"), ContainerPath: "/cloudfield-cache", Kind: runtime.MountCache}
	poolDir := filepath.Join(e.root, imagesDir, "caches", cachePool(pool))
	t.Cleanup(func() { _ = os.RemoveAll(poolDir) })
	newest := func() string {
		name, _ := os.Readlink(filepath.Join(poolDir, "current"))
		return name
	}
	spare := func(key string) {
		t.Helper()
		t.Cleanup(func() { _ = e.destroy(context.Background(), key) })
		spec := runtime.Spec{
			Image: "docker.io/library/ubuntu:24.04", CreationKey: key, Command: []string{"/bin/sh", "-c", "exec sleep infinity"},
			Env: map[string]string{"CLOUDFIELD_RUN_ID": key}, CPULimit: 1, MemoryLimitBytes: 512 << 20, Mounts: []runtime.Mount{pool},
			CacheUnpublished: true,
		}
		if _, err := e.create(t.Context(), key, spec, options{Kind: vmkind.Session, Offline: true}); err != nil {
			t.Fatal(err)
		}
		if err := e.start(t.Context(), key); err != nil {
			t.Fatal(err)
		}
	}

	spare("run-spare-kept")
	if held, err := e.unitMemory("run-spare-kept"); err == nil {
		t.Logf("a started session VM with no agent holds %d MiB of the host", held>>20)
	}
	vmRun(t, e, "run-spare-kept", "echo spare > /cloudfield-cache/marker && sync")
	before := newest()
	if err := e.stop(t.Context(), "run-spare-kept", 2*time.Second); err != nil {
		t.Fatal(err)
	}
	e.promotions.Wait()
	if got := newest(); got != before {
		t.Fatalf("a stopped spare VM changed the pool's newest cache from %q to %q", before, got)
	}

	spare("run-spare-claimed")
	vmRun(t, e, "run-spare-claimed", "echo claimed > /cloudfield-cache/marker && sync")
	if err := e.publishCache("run-spare-claimed"); err != nil {
		t.Fatal(err)
	}
	if err := e.stop(t.Context(), "run-spare-claimed", 2*time.Second); err != nil {
		t.Fatal(err)
	}
	e.promotions.Wait()
	if got := newest(); got == before {
		t.Fatal("a claimed session's VM did not publish its cache when it stopped")
	}
	rootSession(t, e, "run-spare-next", "docker.io/library/ubuntu:24.04", pool)
	if out, _ := vmRun(t, e, "run-spare-next", "cat /cloudfield-cache/marker"); !strings.Contains(out, "claimed") {
		t.Fatalf("the next session's cache holds %q, want what the claimed session wrote", out)
	}
}
