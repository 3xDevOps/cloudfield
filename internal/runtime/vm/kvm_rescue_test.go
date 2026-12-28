//go:build kvm

package vm

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// TestKVMCheckoutRescueReadsAStoppedVMsWork kills a session VM with work in
// its checkout, as a release ends a guest that stopped answering, and
// rescues the checkout: a VM with one CPU, no network and only copies of
// the session's checkout disk, in a unit held to 1 GiB, serves the work,
// uncommitted files included, and stages it. A rescue cut short and the
// one that succeeds both leave the session's own disk byte for byte as it
// was, and the session starts on it afterwards with its work.
func TestKVMCheckoutRescueReadsAStoppedVMsWork(t *testing.T) {
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wsrescue")
	base := h.workspace(t, ws, 10)
	key := fmt.Sprintf("run-vmrs-%x", time.Now().Unix())
	h.session(t, ws, key, base)
	ctx := t.Context()
	rt, id := &Runtime{vms: h.e}, runtime.ID(idPrefix+key)
	// The image store holds the session's image, so it serves as the
	// rescue image here.
	image := cmp.Or(os.Getenv("CLOUDFIELD_TEST_IMAGE"), checkoutImage)

	visit := func(context.Context, uint64) error {
		return errors.New("unexpected visit to the checkout")
	}
	if err := rt.WithCheckoutRescue(ctx, id, image, visit); !errors.Is(err, ErrRescueIneligible) {
		t.Fatalf("rescue of a running VM = %v, want ErrRescueIneligible", err)
	}
	h.sh(t, key, "echo work > work.txt && git add work.txt && echo more > untracked.txt && sync")
	head := h.sh(t, key, "git rev-parse HEAD")

	if err := h.e.end(ctx, key); err != nil {
		t.Fatal(err)
	}
	src, err := h.e.load(key)
	if err != nil {
		t.Fatal(err)
	}
	diskPath := src.CheckoutDisks[0].Disk.Path
	digest := func() [sha256.Size]byte {
		t.Helper()
		data, readErr := os.ReadFile(diskPath)
		if readErr != nil {
			t.Fatal(readErr)
		}
		return sha256.Sum256(data)
	}
	before := digest()
	if err = rt.WithCheckoutRescue(ctx, id, "localhost/no-such-image:1", visit); !errors.Is(err, ErrRescueImage) {
		t.Fatalf("rescue from an image the machine lacks = %v, want ErrRescueImage", err)
	}
	unchanged := func(after string) {
		t.Helper()
		if digest() != before {
			t.Errorf("the session's checkout disk changed %s", after)
		}
		if up, upErr := h.e.running(ctx, "rescue"); upErr != nil || up {
			t.Errorf("the rescue VM's unit %s: running %v, %v", after, up, upErr)
		}
		if _, statErr := os.Stat(h.e.dir("rescue")); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("the rescue VM's folder %s: %v", after, statErr)
		}
		now, loadErr := h.e.load(key)
		if loadErr != nil || now.WakeCount != src.WakeCount || now.Boots != src.Boots {
			t.Errorf("the session VM's record %s: %+v, %v", after, now, loadErr)
		}
	}

	cut, cancel := context.WithCancel(ctx)
	err = rt.WithCheckoutRescue(cut, id, image, func(ctx context.Context, _ uint64) error {
		g, gitErr := rt.Git(ctx, domain.RunID(key))
		if gitErr != nil {
			return gitErr
		}
		// A write the cut rescue leaves in the copy alone.
		if gitErr = g.WriteFile(ctx, key, "stray.txt", []byte("stray\n"), ""); gitErr != nil {
			return gitErr
		}
		cancel()
		<-ctx.Done()
		return ctx.Err()
	})
	cancel()
	if !errors.Is(err, ErrRescueFailed) || errors.Is(err, context.Canceled) {
		t.Fatalf("a rescue cut short = %v, want ErrRescueFailed without the visit's error", err)
	}
	unchanged("after a rescue cut short")

	start := time.Now()
	var served time.Duration
	var peak string
	err = rt.WithCheckoutRescue(ctx, id, image, func(ctx context.Context, wake uint64) error {
		served = time.Since(start)
		if wake != src.WakeCount {
			t.Errorf("the visit got wake %d, and the stopped VM's is %d", wake, src.WakeCount)
		}
		g, gitErr := rt.Git(ctx, domain.RunID(key))
		if gitErr != nil {
			return gitErr
		}
		if _, gitErr = rt.Git(t.Context(), domain.RunID(key)); !errors.Is(gitErr, guest.ErrVMNotRunning) {
			t.Errorf("Git of the stopped VM outside the visit's context = %v, want ErrVMNotRunning", gitErr)
		}
		if got, headErr := g.Head(ctx, key); headErr != nil || got != head {
			t.Errorf("Head from the rescue VM = %q, %v, want %q", got, headErr, head)
		}
		for name, want := range map[string]string{"work.txt": "work\n", "untracked.txt": "more\n"} {
			if data, _, _, readErr := g.ReadFile(ctx, key, name, 1<<20); readErr != nil || string(data) != want {
				t.Errorf("%s from the rescue VM = %q, %v", name, data, readErr)
			}
		}
		if _, _, _, readErr := g.ReadFile(ctx, key, "stray.txt", 1<<20); readErr == nil {
			t.Error("the rescue VM serves a file the rescue cut short wrote to its copy")
		}
		tree, staged, stageErr := g.Stage(ctx, key, false)
		if stageErr != nil || tree == "" || staged != head {
			t.Errorf("Stage in the rescue VM = tree %q on %q, %v", tree, staged, stageErr)
		}
		if _, carryErr := g.Carry(ctx, key); carryErr != nil {
			t.Errorf("Carry in the rescue VM: %v", carryErr)
		}

		rec, loadErr := h.e.load("rescue")
		if loadErr != nil {
			return loadErr
		}
		guestHelper, helperErr := h.e.helper("rescue")
		if helperErr != nil {
			return helperErr
		}
		inGuest := func(script string) string {
			t.Helper()
			code, out, runErr := h.e.runAsRoot(ctx, guestHelper, rec, []string{"/bin/sh", "-c", script})
			if runErr != nil || code != 0 {
				t.Fatalf("%s in the rescue VM: %d, %v: %s", script, code, runErr, out)
			}
			return strings.TrimSpace(out)
		}
		if nets := inGuest("ls /sys/class/net"); nets != "lo" {
			t.Errorf("the rescue VM's network devices: %q", nets)
		}
		serials := strings.Fields(inGuest("for f in /sys/block/vd*/serial; do cat $f; echo; done"))
		slices.Sort(serials)
		if want := []string{"data", "helper", "repo0", "root"}; !slices.Equal(serials, want) {
			t.Errorf("the rescue VM's disks: %v, want %v", serials, want)
		}
		if cpus := inGuest("nproc"); cpus != "1" {
			t.Errorf("the rescue VM has %s CPUs", cpus)
		}
		if mounts := inGuest("grep -c -e virtiofs -e fuse /proc/mounts || true"); mounts != "0" {
			t.Errorf("the rescue VM mounts %s shared or home filesystems", mounts)
		}
		if again := rt.WithCheckoutRescue(ctx, id, image, visit); !errors.Is(again, ErrRescueBusy) {
			t.Errorf("a second rescue during the first = %v, want ErrRescueBusy", again)
		}
		unit := h.e.cgroup("rescue")
		if limit, readErr := os.ReadFile(filepath.Join(unit, "memory.max")); readErr != nil || strings.TrimSpace(string(limit)) != strconv.Itoa(rescueUnitMiB<<20) {
			t.Errorf("the rescue VM's unit may hold %q, %v, want 1 GiB", limit, readErr)
		}
		if events, readErr := os.ReadFile(filepath.Join(unit, "memory.events")); readErr != nil || !strings.Contains(string(events), "\noom_kill 0\n") {
			t.Errorf("the rescue VM's unit ran out of memory: %q, %v", events, readErr)
		}
		data, _ := os.ReadFile(filepath.Join(unit, "memory.peak"))
		peak = strings.TrimSpace(string(data))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the rescue VM served the checkout %s after the call, and the rescue took %s; its unit held at most %s bytes of its 1 GiB", served, time.Since(start), peak)
	unchanged("after a rescue")

	if err = h.e.start(ctx, key); err != nil {
		t.Fatal(err)
	}
	if got := h.sh(t, key, "cat work.txt untracked.txt; ls stray.txt 2>/dev/null; git rev-parse HEAD"); got != "work\nmore\n"+head {
		t.Errorf("the session after its rescue: %q", got)
	}
	if now, loadErr := h.e.load(key); loadErr != nil || now.WakeCount != src.WakeCount+1 {
		t.Errorf("the session's wake count after its next start: %+v, %v, want %d", now, loadErr, src.WakeCount+1)
	}
}

func TestKVMCheckoutRescueNamesOnlyTheDiskThatDidNotMount(t *testing.T) {
	h := newCheckoutHost(t)
	ctx := t.Context()
	key := fmt.Sprintf("run-vmmount-%x", time.Now().Unix())
	run := domain.RunID(key)
	extra := domain.RepoKey(run, 1)
	t.Cleanup(func() { _ = h.git.RemoveRunHistory(context.Background(), run) })
	t.Cleanup(func() { _ = h.e.destroy(context.Background(), key) })
	checkout := func(ws domain.WorkspaceID, id domain.RunID) string {
		t.Helper()
		path, _, err := h.git.CreateRunCheckoutAt(ctx, ws, id, h.workspace(t, ws, 10), "main", domain.DefaultBranchPrefix, "a task", "", false)
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	spec := runtime.Spec{
		Image: cmp.Or(os.Getenv("CLOUDFIELD_TEST_IMAGE"), checkoutImage), CreationKey: key, TTY: true, User: "1000:1000",
		Command: []string{"/bin/sh", "-c", "exec sleep infinity"},
		Env:     map[string]string{"CLOUDFIELD_RUN_ID": key, "HOME": "/home/cloudfield"}, CPULimit: 1, MemoryLimitBytes: 1 << 30,
		WorktreeHostPath: checkout("wsmountmain", run), WorktreeMountPath: domain.PrimaryRepoPath, WorkingDir: domain.PrimaryRepoPath,
		ExtraWorktrees: []runtime.Mount{{HostPath: checkout("wsmountextra", extra), ContainerPath: domain.ExtraReposRoot + "/extra"}},
	}
	if _, err := h.e.create(ctx, key, spec, options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	if err := h.e.start(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err := h.e.end(ctx, key); err != nil {
		t.Fatal(err)
	}
	rec, err := h.e.load(key)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.CheckoutDisks) != 2 || rec.CheckoutDisks[1].Checkout.Key != string(extra) {
		t.Fatalf("checkout disks: %+v", rec.CheckoutDisks)
	}
	// Clear the superblock in the test session's extra overlay.
	path := rec.CheckoutDisks[1].Disk.Path
	if out, writeErr := exec.CommandContext(ctx, "qemu-io", "-f", "qcow2", "-c", "write -z 0 4096", path).CombinedOutput(); writeErr != nil {
		t.Fatalf("prepare unmountable checkout: %v: %s", writeErr, out)
	}
	rt := &Runtime{vms: h.e}
	err = rt.WithCheckoutRescue(ctx, runtime.ID(idPrefix+key), spec.Image, func(context.Context, uint64) error {
		t.Error("the rescue offered a partial checkout set")
		return nil
	})
	failed, ok := err.(*UnreadableCheckoutError)
	if !ok || failed.Wake != rec.WakeCount || !slices.Equal(failed.Keys, []string{string(extra)}) {
		t.Fatalf("rescue of two disks with one failed mount: %v", err)
	}
	if _, err = os.Stat(h.e.dir("rescue")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rescue folder after mount failure: %v", err)
	}
}
