//go:build kvm

package vm

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// TestKVMBootForCaptureCommitsAStoppedVMsWork ends a session VM before its
// final commit, as the host OOM killer does, then boots it for capture: the
// checkout is served again, neither the command nor the setup script runs,
// and the commit holds the work. The next start runs the command again; the
// setup script ran once, at the first boot, as it does for every VM.
func TestKVMBootForCaptureCommitsAStoppedVMsWork(t *testing.T) {
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wscapture")
	base := h.workspace(t, ws, 10)
	key := fmt.Sprintf("run-vmcap-%x", time.Now().Unix())
	run := domain.RunID(key)
	t.Cleanup(func() { _ = h.e.destroy(context.Background(), key) })
	t.Cleanup(func() { _ = h.git.RemoveRunHistory(context.Background(), run) })
	checkout, _, err := h.git.CreateRunCheckoutAt(t.Context(), ws, run, base, "main", domain.DefaultBranchPrefix, "a task", "", false)
	if err != nil {
		t.Fatal(err)
	}
	spec := runtime.Spec{
		Image: cmp.Or(os.Getenv("CLOUDFIELD_TEST_IMAGE"), checkoutImage), CreationKey: key, TTY: true, User: "1000:1000",
		Command:     []string{"/bin/sh", "-c", "echo main >> /workspace/ran; exec sleep infinity"},
		SetupScript: "echo setup >> /workspace/ran",
		Env:         map[string]string{"CLOUDFIELD_RUN_ID": key, "HOME": "/home/cloudfield"}, CPULimit: 1, MemoryLimitBytes: 1 << 30,
		WorktreeHostPath: checkout, WorktreeMountPath: "/workspace", WorkingDir: "/workspace",
	}
	ctx := t.Context()
	if _, err = h.e.create(ctx, key, spec, options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	if err = h.e.start(ctx, key); err != nil {
		t.Fatal(err)
	}
	waitRan := func(want string) {
		t.Helper()
		h.sh(t, key, fmt.Sprintf(`for i in $(seq 100); do [ "$(cat ran)" = '%s' ] && exit 0; sleep 0.1; done; cat ran; exit 1`, want))
	}
	waitRan("setup\nmain")
	// A kill loses what the guest had not yet written to its disks.
	h.sh(t, key, "echo work > work.txt && sync")

	h.e.kill(ctx, key)
	member := domain.GitIdentity{Name: "Member", Email: "member@localhost"}
	if _, err = h.git.CommitAll(ctx, run, "wip: a task", member, nil); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Fatalf("commit of a VM that stopped = %v, want ErrVMNotRunning", err)
	}
	start := time.Now()
	rt, id := &Runtime{vms: h.e}, runtime.ID(idPrefix+key)
	if err = rt.BootForCapture(ctx, id); err != nil {
		t.Fatal(err)
	}
	t.Logf("boot for capture took %s", time.Since(start))
	if !rt.CaptureCold(id) {
		t.Error("a stopped VM booted for capture reads not cold")
	}
	commit, err := h.git.CommitAll(runtime.ForCapture(ctx), run, "wip: a task", member, nil)
	if err != nil || commit == "" {
		t.Fatalf("commit of a VM booted for capture = %q, %v", commit, err)
	}
	store := filepath.Join(filepath.Dir(h.repos), "checkouts", key+".diffsnap")
	if got := hostGit(t, store, "show", commit+":work.txt"); got != "work" {
		t.Errorf("the commit holds work.txt %q", got)
	}
	if got := hostGit(t, store, "show", commit+":ran"); got != "setup\nmain" {
		t.Errorf("the boot for capture ran the command or setup script: ran is %q", got)
	}
	rt.EndCapture(id)
	restarted := &Runtime{vms: newEngine(h.e.cfg, h.e.units, h.e.dial)}
	if !rt.CaptureCold(id) || !restarted.CaptureCold(id) {
		t.Errorf("after EndCapture a VM that runs captureMain reads cold %v, and to a restarted server %v; want both", rt.CaptureCold(id), restarted.CaptureCold(id))
	}
	if err = rt.Save(ctx, id); err == nil {
		t.Error("a VM that runs captureMain was saved")
	}
	if err = h.e.stop(ctx, key, time.Second); err != nil {
		t.Fatal(err)
	}
	if rt.CaptureCold(id) {
		t.Error("a stopped VM reads cold")
	}

	if err = h.e.start(ctx, key); err != nil {
		t.Fatal(err)
	}
	waitRan("setup\nmain\nmain")
	if rt.CaptureCold(id) {
		t.Error("a VM started with its own command reads cold")
	}
}

// TestKVMTheEndOfAHaltedVMFreezesItsSession halts a session VM whose writer
// still runs, as the disk guard does, then boots it for capture: the
// session comes back frozen, so the writer does not run on past its end and
// the capture's commit holds what it last wrote.
func TestKVMTheEndOfAHaltedVMFreezesItsSession(t *testing.T) {
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wshaltcap")
	base := h.workspace(t, ws, 10)
	key := fmt.Sprintf("run-vmhc-%x", time.Now().Unix())
	h.session(t, ws, key, base)
	run, ctx := domain.RunID(key), t.Context()
	// Until EndCapture the guest serves only the capture's calls; any other
	// read gets the recorded snapshot, which never changes.
	capture := runtime.ForCapture(ctx)
	h.sh(t, key, "date +%s%N > tick; (while :; do date +%s%N > tick.new && mv tick.new tick; sleep 0.05; done) >/dev/null 2>&1 &")
	tick := func() string {
		t.Helper()
		got, err := h.git.FilesRead(capture, ws, run, "", "tick", 0)
		if err != nil {
			t.Fatal(err)
		}
		return string(got.Content)
	}
	if err := h.e.halt(ctx, key); err != nil {
		t.Fatal(err)
	}
	rt, id := &Runtime{vms: h.e}, runtime.ID(idPrefix+key)
	if err := rt.BootForCapture(ctx, id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rt.EndCapture(id) })
	if rec, err := h.e.load(key); err != nil || !rec.Frozen {
		t.Fatalf("the session of a halted VM booted for capture reads frozen %v, %v; want frozen", rec != nil && rec.Frozen, err)
	}
	if rt.CaptureCold(id) {
		t.Error("a halted VM booted for capture reads cold")
	}
	frozen := tick()
	time.Sleep(300 * time.Millisecond)
	if now := tick(); now != frozen {
		t.Fatalf("a halted VM booted for capture runs its session on: tick %q then %q", frozen, now)
	}
	commit, err := h.git.CommitAll(capture, run, "wip: a task", domain.GitIdentity{Name: "Member", Email: "member@localhost"}, nil)
	if err != nil || commit == "" {
		t.Fatalf("commit of a halted VM booted for capture = %q, %v", commit, err)
	}
	store := filepath.Join(filepath.Dir(h.repos), "checkouts", key+".diffsnap")
	if got := hostGit(t, store, "show", commit+":tick"); got != strings.TrimSpace(frozen) {
		t.Fatalf("the capture's commit holds tick %q, want %q", got, frozen)
	}
}

// TestKVMTheEndOfASavedVM ends a session VM a sleep saved while its writer
// ran, step by step as the end job does: the capture boot restores the
// saved memory with the session frozen, the commit holds what the session
// last wrote and is published, and once the VM is removed its checkout
// disk goes, the work on the session's branch.
func TestKVMTheEndOfASavedVM(t *testing.T) {
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wssavedend")
	base := h.workspace(t, ws, 10)
	key := fmt.Sprintf("run-vmse-%x", time.Now().Unix())
	h.session(t, ws, key, base)
	run, ctx := domain.RunID(key), t.Context()
	capture := runtime.ForCapture(ctx)
	h.sh(t, key, "echo work > work.txt; date +%s%N > tick; (while :; do date +%s%N > tick.new && mv tick.new tick; sleep 0.05; done) >/dev/null 2>&1 &")
	if err := h.e.save(ctx, key); err != nil {
		t.Fatal(err)
	}
	h.git.StopDiffWatch(run)
	rt, id := &Runtime{vms: h.e}, runtime.ID(idPrefix+key)
	if err := rt.BootForCapture(ctx, id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rt.EndCapture(id) })
	// A restored guest runs from the saved memory file, which stays until
	// the guest stops; a boot from the disks drops it.
	if _, err := os.Stat(h.e.path(key, snapshotDir)); err != nil {
		t.Fatalf("the capture boot did not restore the saved memory: %v", err)
	}
	if rec, err := h.e.load(key); err != nil || !rec.Frozen {
		t.Fatalf("the session of a saved VM booted for capture reads frozen %v, %v; want frozen", rec != nil && rec.Frozen, err)
	}
	if rt.CaptureCold(id) {
		t.Error("a saved VM restored for capture reads cold")
	}
	tick := func() string {
		t.Helper()
		got, err := h.git.FilesRead(capture, ws, run, "", "tick", 0)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(got.Content))
	}
	frozen := tick()
	time.Sleep(300 * time.Millisecond)
	if now := tick(); now != frozen {
		t.Fatalf("a saved VM booted for capture runs its session on: tick %q then %q", frozen, now)
	}
	commit, err := h.git.CommitAll(capture, run, "cloudfield: a task", keptMember, nil)
	if err != nil || commit == "" {
		t.Fatalf("commit of a saved VM booted for capture = %q, %v", commit, err)
	}
	if published, publishErr := h.git.PublishRunBranch(capture, run); publishErr != nil || published != commit {
		t.Fatalf("publish of the end's commit %s = %s, %v", commit, published, publishErr)
	}
	if err = h.git.CheckUncarried(capture, run); err != nil {
		t.Fatal(err)
	}
	rt.EndCapture(id)
	if err = h.e.destroy(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err = h.git.RemoveRunCheckout(ctx, run); err != nil {
		t.Fatalf("RemoveRunCheckout of a checkout whose work is published = %v, want it removed", err)
	}
	if _, err = os.Stat(filepath.Join(filepath.Dir(h.repos), "checkouts", key, "disk.qcow2")); !os.IsNotExist(err) {
		t.Fatalf("the removed checkout's disk: %v, want it gone", err)
	}
	repo := filepath.Join(h.repos, string(ws)+".git")
	for name, want := range map[string]string{"work.txt": "work", "tick": frozen} {
		if got := hostGit(t, repo, "show", commit+":"+name); got != want {
			t.Errorf("the session's branch holds %s %q, want %q", name, got, want)
		}
	}
}

// TestKVMSavedMemoryThatWillNotLoadFallsBackToTheDisks ends a saved session
// VM whose saved memory no longer loads: the capture boot starts it from
// its disks instead, which hold what the session wrote before the save,
// since a save syncs the guest first.
func TestKVMSavedMemoryThatWillNotLoadFallsBackToTheDisks(t *testing.T) {
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wsnoload")
	base := h.workspace(t, ws, 10)
	key := fmt.Sprintf("run-vmnl-%x", time.Now().Unix())
	h.session(t, ws, key, base)
	run, ctx := domain.RunID(key), t.Context()
	h.sh(t, key, "echo work > work.txt")
	if err := h.e.save(ctx, key); err != nil {
		t.Fatal(err)
	}
	h.git.StopDiffWatch(run)
	if err := os.Remove(filepath.Join(h.e.path(key, snapshotDir), "config.json")); err != nil {
		t.Fatal(err)
	}
	rt, id := &Runtime{vms: h.e}, runtime.ID(idPrefix+key)
	if err := rt.BootForCapture(ctx, id); err != nil {
		t.Fatalf("capture boot of a VM whose saved memory does not load = %v, want it started from its disks", err)
	}
	t.Cleanup(func() { rt.EndCapture(id) })
	if !rt.CaptureCold(id) {
		t.Error("a VM started from its disks for capture reads not cold")
	}
	commit, err := h.git.CommitAll(runtime.ForCapture(ctx), run, "cloudfield: a task", keptMember, nil)
	if err != nil || commit == "" {
		t.Fatalf("commit of a VM started from its disks for capture = %q, %v", commit, err)
	}
	store := filepath.Join(filepath.Dir(h.repos), "checkouts", key+".diffsnap")
	if got := hostGit(t, store, "show", commit+":work.txt"); got != "work" {
		t.Fatalf("the commit holds work.txt %q, want what the session wrote before its save", got)
	}
}
