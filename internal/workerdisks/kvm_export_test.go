//go:build kvm

package workerdisks

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
)

// finish ends the session and has the machine itself power its VM off
// and read it, with no call to the guest from the test: the machine's
// export of a finished session, under one hold of the VM's lock. It
// copies the state disk to dir and, with flatten set, flattens the
// checkout there, both while the VM's unit is down.
func (c *kvmCalls) finish(create, dir string, flatten bool) (state string, flat gitengine.FlatDisk) {
	c.t.Helper()
	ctx := c.t.Context()
	if r := c.do(ctx, &hostpb.CallRequest{Op: "stop"}); r.GetStatus() != hostcall.StatusDone {
		c.t.Fatalf("stop = %v", r)
	}
	key := checkoutKey(kvmTeam, c.run)
	unit := "cloudfield-vm-" + key + ".service"
	active := func() string {
		out, _ := exec.Command("systemctl", "is-active", unit).Output()
		return strings.TrimSpace(string(out))
	}
	lingering, err := c.m.host.State(ctx, key)
	if err != nil || !lingering.Exited || !lingering.UnitActive || lingering.WakeCount == 0 || active() != "active" {
		c.t.Fatalf("after its stop the VM is %+v, %v, its unit %s: want its session ended and its unit up", lingering, err, active())
	}
	allowed := func(hostvm.Exported) error { return nil }
	unvisited := func(hostvm.Exported) error {
		c.t.Error("a refused export was shown the VM")
		return nil
	}
	// A lingering VM is neither read as stopped nor released, and an
	// export for another wake, or one its caller does not allow, leaves
	// it up.
	refused := errors.New("not allowed")
	for name, exportErr := range map[string]error{
		"an export of a stopped VM":     c.m.teams.ExportStopped(ctx, c.run, c.generation, unvisited),
		"an export at another wake":     c.m.teams.ExportFinished(ctx, c.run, c.generation, lingering.WakeCount+1, allowed, unvisited),
		"an export that is not allowed": c.m.teams.ExportFinished(ctx, c.run, c.generation, lingering.WakeCount, func(hostvm.Exported) error { return refused }, unvisited),
		"a release":                     c.m.teams.Release(ctx, c.run, c.generation, func(hostvm.Held) (string, error) { return strings.Repeat("ef", 32), nil }),
	} {
		if exportErr == nil {
			c.t.Fatalf("%s took a VM that lingers after its session ended", name)
		}
	}
	if active() != "active" {
		c.t.Fatalf("a refused export left the VM's unit %s", active())
	}

	state = filepath.Join(dir, fmt.Sprintf("state-%d.img", c.generation))
	err = c.m.teams.ExportFinished(ctx, c.run, c.generation, lingering.WakeCount, allowed, func(e hostvm.Exported) error {
		// The unit is down before a byte of either disk is read.
		if now := active(); now == "active" || now == "deactivating" {
			return fmt.Errorf("the VM's unit is %s while its disks are read", now)
		}
		if !e.Clean || !e.Stopped || e.Wake != lingering.WakeCount || e.State == nil {
			return fmt.Errorf("the finished VM was shown as %+v", e)
		}
		out, createErr := os.Create(state)
		if createErr != nil {
			return createErr
		}
		_, copyErr := io.Copy(out, e.State)
		if copyErr = errors.Join(copyErr, out.Close()); copyErr != nil || !flatten {
			return copyErr
		}
		var flatErr error
		flat, flatErr = c.m.provider.FlattenCheckout(ctx, kvmTeam, c.run, c.generation, create, filepath.Join(dir, "checkout.raw"))
		return flatErr
	})
	if err != nil {
		c.t.Fatal(err)
	}
	if after, stateErr := c.m.host.State(ctx, key); stateErr != nil || after.UnitActive || !after.Exited {
		c.t.Fatalf("after its export the VM is %+v, %v", after, stateErr)
	}
	return state, flat
}

// The same restore as the test beside this one, with the machine's own
// step in place of that test's call to the guest: a session whose work is
// done is powered off, read and flattened by its machine's export of a
// finished session, at the wake its work was done at, then released. The
// test never reaches into the guest to stop it, on either machine.
func TestKVMWorkerDisksExportAFinishedSessionThroughItsMachine(t *testing.T) {
	src, dst := newKVMMachine(t, "src"), newKVMMachine(t, "dst")
	ctx := t.Context()
	pack, stage := seedPack(t)
	stage.Origin = "https://example.org/team/repo.git"
	src.receive(t, pack, stage)
	dst.receive(t, pack, stage)
	run := fmt.Sprintf("run-e%x", os.Getpid())
	scratch := t.TempDir()

	first := hostvm.Binding{Team: kvmTeam, Run: run, Generation: 1, Create: "create-1", Checkout: stage}
	if err := src.provider.Prepare(ctx, first); err != nil {
		t.Fatal(err)
	}
	wrote := fmt.Sprintf(`git -C %[1]s rev-parse HEAD > %[2]s/head && echo staged > %[1]s/staged.txt && git -C %[1]s add staged.txt && echo loose > %[1]s/loose.txt && exec sleep infinity`, kvmTarget, kvmState)
	one := &kvmCalls{t: t, m: src, run: run, generation: 1}
	vsock := one.start(first.Create, kvmSpec(run, stage, wrote))
	inGuest(t, vsock, fmt.Sprintf(`test "$(git -C %s remote get-url origin)" = %s`, kvmTarget, stage.GetOrigin()))
	inGuest(t, vsock, fmt.Sprintf(`test "$(cat %s/head)" = %s && test "$(cat %s/loose.txt)" = loose && git -C %s diff --cached --quiet --exit-code; test $? = 1`, kvmState, stage.GetCommit(), kvmTarget, kvmTarget))
	state, flat := one.finish(first.Create, scratch, true)
	src.release(t, run, 1, strings.Repeat("ab", 32))

	// The session's script never synced: what the next generation finds
	// is what the machine's power-off wrote out.
	second := hostvm.Binding{Team: kvmTeam, Run: run, Generation: 2, Create: "create-2", Checkout: stage}
	if err := dst.provider.StageState(ctx, second, []string{kvmStateName}, imageOf(t, state)); err != nil {
		t.Fatal(err)
	}
	if err := dst.provider.StageCheckout(ctx, second, flatImage(t, flat)); err != nil {
		t.Fatal(err)
	}
	two := &kvmCalls{t: t, m: dst, run: run, generation: 2}
	vsock = two.start(second.Create, kvmSpec(run, stage, "exec sleep infinity"))
	inGuest(t, vsock, fmt.Sprintf(`test "$(git -C %s remote get-url origin)" = %s`, kvmTarget, stage.GetOrigin()))
	inGuest(t, vsock, fmt.Sprintf(`test "$(cat %s/head)" = %s`, kvmState, stage.GetCommit()))
	inGuest(t, vsock, fmt.Sprintf(`cd %s && test "$(git rev-parse --abbrev-ref HEAD)" = %s && test "$(git status --porcelain | sort | tr '\n' ,)" = "?? loose.txt,A  staged.txt," && test "$(cat loose.txt)" = loose && test "$(cat staged.txt)" = staged`, kvmTarget, stage.GetBranch()))
	two.finish(second.Create, scratch, false)
	dst.release(t, run, 2, strings.Repeat("cd", 32))
}
