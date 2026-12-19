//go:build kvm

package vm

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// TestKVMCheckoutRescueReadsAStoppedVMsWork kills a session VM with work in
// its checkout, as a release ends a guest that stopped answering, and
// rescues the checkout: a VM with one CPU, no network and only copies of
// the session's checkout disk serves the work, uncommitted files included,
// and stages it. A rescue cut short and the one that succeeds both leave
// the session's own disk byte for byte as it was, and the session starts
// on it afterwards with its work.
func TestKVMCheckoutRescueReadsAStoppedVMsWork(t *testing.T) {
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wsrescue")
	base := h.workspace(t, ws, 10)
	key := fmt.Sprintf("run-vmrs-%x", time.Now().Unix())
	h.session(t, ws, key, base)
	ctx := t.Context()
	rt, id := &Runtime{vms: h.e}, runtime.ID(idPrefix+key)

	visit := func(context.Context, uint64) error {
		t.Error("the visit ran")
		return nil
	}
	if err := rt.WithCheckoutRescue(ctx, id, visit); err == nil || !strings.Contains(err.Error(), "it runs") {
		t.Fatalf("rescue of a running VM = %v, want it refused", err)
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
	err = rt.WithCheckoutRescue(cut, id, func(ctx context.Context, _ uint64) error {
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
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("a rescue cut short = %v", err)
	}
	unchanged("after a rescue cut short")

	start := time.Now()
	var served time.Duration
	err = rt.WithCheckoutRescue(ctx, id, func(ctx context.Context, wake uint64) error {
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
		helper, helperErr := h.e.helper("rescue")
		if helperErr != nil {
			return helperErr
		}
		inGuest := func(script string) string {
			t.Helper()
			code, out, runErr := h.e.runAsRoot(ctx, helper, rec, []string{"/bin/sh", "-c", script})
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
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the rescue VM served the checkout %s after the call, and the rescue took %s", served, time.Since(start))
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
