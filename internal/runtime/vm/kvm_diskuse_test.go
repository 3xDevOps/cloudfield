//go:build kvm

package vm

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

// TestKVMDiskUseFollowsWhatTheGuestKeeps writes to a VM's raw data disk and
// its qcow2 root disk, then deletes what it wrote: the host blocks its disks
// take grow, stop growing while the VM is paused, and come back through
// discard.
func TestKVMDiskUseFollowsWhatTheGuestKeeps(t *testing.T) {
	e := kvmEngine(t)
	const key = "run-vmdiskuse"
	rootSession(t, e, key, "docker.io/library/ubuntu:24.04")
	id := runtime.ID(idPrefix + key)
	use := func() int64 {
		t.Helper()
		all, err := e.diskUse()
		if err != nil {
			t.Fatal(err)
		}
		return all[id].Total()
	}
	before := use()
	if out, code := vmRun(t, e, key, "head -c 536870912 /dev/urandom > /tmp/big && head -c 268435456 /dev/urandom > /opt/big && sync && echo wrote"); code != 0 || !strings.Contains(out, "wrote") {
		t.Fatalf("write: %d %q", code, out)
	}
	grown := use()
	t.Logf("the disks took %d MiB, then %d MiB after 768 MiB of writes", before>>20, grown>>20)
	if grown-before < 700<<20 {
		t.Fatalf("disk use grew %d MiB for 768 MiB written", (grown-before)>>20)
	}
	// A pause, which the scheduler's disk guard makes, stops a writer.
	vmRun(t, e, key, "setsid sh -c 'for i in $(seq 200); do head -c 8388608 /dev/urandom >> /tmp/grow; sync; done' </dev/null >/dev/null 2>&1 &")
	growth := func() int64 {
		start := use()
		time.Sleep(2 * time.Second)
		return use() - start
	}
	if g := growth(); g <= 0 {
		t.Fatalf("a running writer grew the disks %d bytes in 2 s", g)
	}
	if err := e.pause(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if g := growth(); g != 0 {
		t.Errorf("a paused VM's disks grew %d bytes in 2 s", g)
	}
	if err := e.resume(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if g := growth(); g <= 0 {
		t.Errorf("a resumed writer grew the disks %d bytes in 2 s", g)
	}
	if out, code := vmRun(t, e, key, "pkill -f 'se[q] 200'; sleep 0.5; rm -f /tmp/grow /tmp/big /opt/big && sync && echo deleted"); code != 0 || !strings.Contains(out, "deleted") {
		t.Fatalf("delete: %d %q", code, out)
	}
	deadline := time.Now().Add(30 * time.Second)
	for use()-before > 64<<20 {
		if time.Now().After(deadline) {
			t.Fatalf("after the deletes the disks still take %d MiB more than before", (use()-before)>>20)
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("after the deletes the disks take %d MiB", use()>>20)
}

// TestKVMHoldStopsAWriterThatLeftTheFrozenSession runs root in a VM whose
// checkout is on its own disk, where Pause only freezes the session: a
// writer that moved out of the session's cgroup keeps writing through the
// freeze, and HoldDisks stops it until Resume.
func TestKVMHoldStopsAWriterThatLeftTheFrozenSession(t *testing.T) {
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wsdiskhold")
	base := h.workspace(t, ws, 20)
	key := fmt.Sprintf("run-vmhold-%x", time.Now().Unix())
	t.Cleanup(func() { _ = h.e.destroy(context.Background(), key) })
	t.Cleanup(func() { _ = h.git.RemoveRunHistory(context.Background(), domain.RunID(key)) })
	checkout, _, err := h.git.CreateRunCheckoutAt(t.Context(), ws, domain.RunID(key), base, "main", domain.DefaultBranchPrefix, "a task", "", false)
	if err != nil {
		t.Fatal(err)
	}
	h.boot(t, key, checkout, "0:0")
	id := runtime.ID(idPrefix + key)
	growth := func() int64 {
		t.Helper()
		before, err := h.e.diskUse()
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
		after, err := h.e.diskUse()
		if err != nil {
			t.Fatal(err)
		}
		return after[id].Total() - before[id].Total()
	}
	h.sh(t, key, "setsid sh -c 'echo $$ > /sys/fs/cgroup/cgroup.procs; for i in $(seq 200); do head -c 8388608 /dev/urandom >> /tmp/grow; sync; done' </dev/null >/dev/null 2>&1 &")
	if err := h.e.pause(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if g := growth(); g <= 0 {
		t.Fatalf("a writer outside the frozen session grew the disks %d bytes; the test needs it to escape the freeze", g)
	}
	if err := h.e.holdDisks(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if g := growth(); g != 0 {
		t.Errorf("a held VM's disks grew %d bytes in 2 s", g)
	}
	if err := h.e.resume(t.Context(), key); err != nil {
		t.Fatalf("resume of a frozen, held VM: %v", err)
	}
	if g := growth(); g <= 0 {
		t.Errorf("after the resume the writer grew the disks %d bytes", g)
	}
	h.sh(t, key, "pkill -f 'se[q] 200'; rm -f /tmp/grow")
}

// TestKVMDiskPartsMatchDu measures a saved session VM part by part against
// du of the same files: its disks, the memory its save wrote, and the
// prepared base of its checkout disk, which counts once no kept disk links
// it.
func TestKVMDiskPartsMatchDu(t *testing.T) {
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wsdiskparts")
	base := h.workspace(t, ws, 20)
	key := fmt.Sprintf("run-vmparts-%x", time.Now().Unix())
	h.session(t, ws, key, base, runtime.Mount{HostPath: t.TempDir(), ContainerPath: "/tmp", Kind: runtime.MountScratch})
	id := runtime.ID(idPrefix + key)
	parts := func() runtime.DiskParts {
		t.Helper()
		all, err := h.e.diskUse()
		if err != nil {
			t.Fatal(err)
		}
		return all[id]
	}
	du := func(path string) int64 {
		t.Helper()
		out, err := exec.Command("du", "-s", "-B1", path).Output()
		if err != nil {
			t.Fatalf("du %s: %v", path, err)
		}
		n, err := strconv.ParseInt(strings.Fields(string(out))[0], 10, 64)
		if err != nil {
			t.Fatalf("du %s: %q: %v", path, out, err)
		}
		return n
	}
	before := parts()
	h.sh(t, key, "head -c 268435456 /dev/urandom > /tmp/big && sync")
	if err := h.e.save(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	rec, err := h.e.load(key)
	if err != nil {
		t.Fatal(err)
	}
	p := parts()
	t.Logf("the saved session takes %+v", p)
	if p.Data-before.Data < 240<<20 {
		t.Errorf("the data disk grew %d MiB for 256 MiB written to /tmp", (p.Data-before.Data)>>20)
	}
	if p.Memory == 0 || p.Base != 0 {
		t.Errorf("saved memory %d bytes, base %d; want the save counted and the base a kept disk links left out", p.Memory, p.Base)
	}
	// du counts the snapshot directory's own block too.
	for _, c := range []struct {
		part  string
		got   int64
		path  string
		slack int64
	}{
		{"root", p.Root, rec.Root.Path, 0},
		{"data", p.Data, rec.Data.Path, 0},
		{"checkout", p.Checkouts, rec.CheckoutDisks[0].Disk.Path, 0},
		{"saved memory", p.Memory, h.e.path(key, snapshotDir), 64 << 10},
	} {
		if d := du(c.path); c.got > d || d-c.got > c.slack {
			t.Errorf("the %s part is %d bytes, du of %s %d", c.part, c.got, c.path, d)
		}
	}
	if err = h.e.cfg.Images.(*vmimage.Store).ForgetCheckoutDisks(string(ws)); err != nil {
		t.Fatal(err)
	}
	prepared := filepath.Join(filepath.Dir(h.repos), "vm", "images", "prepared", "checkout-"+string(ws)+"-"+base+"-1000-1000.xfs", "disk.raw")
	if got, want := parts().Base, du(prepared); got == 0 || got != want {
		t.Errorf("with no kept disk the base part is %d bytes, du of the prepared disk %d", got, want)
	}
}
