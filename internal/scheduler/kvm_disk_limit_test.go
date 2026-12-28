//go:build kvm

package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"golang.org/x/sys/unix"
)

// TestKVMDiskLimitFailsWritesAndKeepsTheSession has an Enhanced session's
// agent write past its disk limit in a real VM whose checkout is on a disk
// of its own: a write to /tmp fails at the limit with "No space left on
// device", a write and a commit in the checkout still work, and filling the
// checkout fails too. The session keeps its VM, its agent and its turn, and
// nothing commits its work. Once the guest has room after deletion,
// /tmp takes a write again. Each fill asks for 1.5 GiB, a
// GiB past any room it has, so one the guest lets through ends by itself.
func TestKVMDiskLimitFailsWritesAndKeepsTheSession(t *testing.T) {
	const limit = 512 << 20
	e, vms := kvmGitEnv(t, func(*vm.Config) {}, func(cfg *Config) { cfg.RunDiskBytes = limit })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	cid := runtime.ID(sc.ContainerID)
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
		defer ccancel()
		_ = vms.Destroy(cctx, cid)
	})
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		code, out, errOut, err := vms.Exec(ctx, cid, []string{"sh", "-c", "df -k / /tmp /workspace 2>&1; stat -f /workspace 2>&1; grep -H . /sys/fs/ext4/*/reserved_clusters 2>&1; dmesg 2>&1 | tail -40"}, "")
		t.Logf("the guest's disks: exit %d, error %v, stdout %q, stderr %q", code, err, out, errOut)
		if d := e.sched.Sandbox(run.ID).Disk; d != nil {
			t.Logf("the host's last measure: %d bytes of a %d byte bound", d.Bytes, d.BoundBytes)
		}
		var st unix.Statfs_t
		err = unix.Statfs(filepath.Dir(os.Getenv("TMPDIR")), &st)
		t.Logf("the host has %d MiB free beside the test's store: %v", int64(st.Bavail)*st.Bsize>>20, err)
	})
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	sess := e.sched.acp.session(run.ID)
	// The guard checks every second, as a server's does every 5 seconds, and
	// renews the guest's budget, which the guest drops after 30 seconds.
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			e.sched.guardVMDisks(t.Context())
			select {
			case <-stop:
				return
			case <-time.After(time.Second):
			}
		}
	}()
	defer func() {
		close(stop)
		<-stopped
	}()
	waitFor(t, "the guard's first measure of the sandbox", func() bool { return e.sched.Sandbox(run.ID).Disk != nil })
	tmpAvailable := func() int64 {
		_, out, _, execErr := vms.Exec(t.Context(), cid, []string{"df", "-B1", "--output=avail", "/tmp"}, "")
		fields := strings.Fields(out)
		if execErr != nil || len(fields) == 0 {
			t.Fatalf("df of /tmp printed %q: %v", out, execErr)
		}
		avail, parseErr := strconv.ParseInt(fields[len(fields)-1], 10, 64)
		if parseErr != nil {
			t.Fatalf("df of /tmp printed %q: %v", out, parseErr)
		}
		return avail
	}
	waitFor(t, "the guest to apply its budget", func() bool { return tmpAvailable() < limit })

	said, ended := kvmTurn(t, e, run.ID, 2, acpmock.PromptRun+"timeout 110 head -c 1610612736 /dev/zero > /tmp/big; echo tmp=$?")
	if !ended || !strings.Contains(said, "No space left on device") || !strings.Contains(said, "tmp=1") {
		t.Fatalf("a write to /tmp past the limit printed %q, turn ended %v; want No space left on device and the turn ended", said, ended)
	}
	const commit = "(cd /workspace && head -c 1048576 /dev/urandom > edit.bin && git add edit.bin && " +
		"git -c user.name=Agent -c user.email=agent@localhost commit -qm 'at the limit'); echo commit=$?"
	if said, ended = kvmTurn(t, e, run.ID, 3, acpmock.PromptRun+commit); !ended || !strings.Contains(said, "commit=0") {
		t.Fatalf("a write and a commit in the checkout at the limit printed %q, turn ended %v; want both done", said, ended)
	}
	said, ended = kvmTurn(t, e, run.ID, 4, acpmock.PromptRun+"timeout 110 head -c 1610612736 /dev/zero > /workspace/big; echo checkout=$?")
	if !ended || !strings.Contains(said, "No space left on device") || !strings.Contains(said, "checkout=1") {
		t.Fatalf("a write to the checkout past its commit room printed %q, turn ended %v; want No space left on device and the turn ended", said, ended)
	}
	waitFor(t, "the guard's measure at the limit", func() bool {
		d := e.sched.Sandbox(run.ID).Disk
		return d != nil && d.BoundBytes > 0 && d.Bytes >= d.BoundBytes
	})
	full := e.sched.Sandbox(run.ID).Disk.Bytes
	if e.sched.acp.session(run.ID) != sess || e.sched.Sandbox(run.ID).State != protocol.SandboxAwake {
		t.Fatalf("sandbox %+v after the writes; want the same agent in its awake sandbox", e.sched.Sandbox(run.ID))
	}
	if found, findErr := vms.FindByCreationKey(t.Context(), string(run.ID)); findErr != nil || found != cid {
		t.Fatalf("the VM of the session at its limit = %s, %v; want it kept", found, findErr)
	}

	if said, ended = kvmTurn(t, e, run.ID, 5, acpmock.PromptRun+"rm -f /tmp/big /workspace/big && sync; echo removed=$?"); !ended || !strings.Contains(said, "removed=0") {
		t.Fatalf("the delete printed %q, turn ended %v", said, ended)
	}
	// Discard can return just one disk's blocks first. The host publishes
	// its measure before the guest applies the new budget.
	for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(time.Second) {
		if d := e.sched.Sandbox(run.ID).Disk; d.Bytes < full-256<<20 && d.BoundBytes-d.Bytes >= 1<<20 && tmpAvailable() >= 1<<20 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("3 minutes after the delete, disk %+v, %d bytes at the limit, %d available on /tmp", e.sched.Sandbox(run.ID).Disk, full, tmpAvailable())
		}
	}
	said, ended = kvmTurn(t, e, run.ID, 6, acpmock.PromptRun+"head -c 1048576 /dev/zero > /tmp/again; echo again=$?; git -C /workspace log --format=%s")
	if !ended || !strings.Contains(said, "again=0") || !strings.Contains(said, "at the limit") || strings.Contains(said, "wip: ") {
		t.Fatalf("a write to /tmp once the files were deleted, and the log, printed %q, turn ended %v; want it written and only the agent's commit", said, ended)
	}
}
