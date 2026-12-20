//go:build kvm

package scheduler

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
)

// TestKVMDiskLimitFailsWritesAndKeepsTheSession has an Enhanced session's
// agent write past its disk limit in a real VM whose checkout is on a disk
// of its own: a write to /tmp fails at the limit with "No space left on
// device", a write and a commit in the checkout still work, and filling the
// checkout fails too. The session keeps its VM, its agent and its turn, and
// nothing commits its work. Once the files are deleted /tmp takes a write
// again.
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
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	sess := e.sched.acp.session(run.ID)
	// No test starts the guard's clock, so each wait runs its check, which
	// tells the guest its budget.
	guarded := func(cond func() bool) func() bool {
		return func() bool {
			e.sched.guardVMDisks(t.Context())
			return cond()
		}
	}
	waitFor(t, "the guard's first measure of the sandbox", guarded(func() bool { return e.sched.Sandbox(run.ID).Disk != nil }))
	waitFor(t, "the guest to apply its budget", func() bool {
		_, out, _, execErr := vms.Exec(t.Context(), cid, []string{"df", "-B1", "--output=avail", "/tmp"}, "")
		fields := strings.Fields(out)
		if execErr != nil || len(fields) == 0 {
			return false
		}
		avail, parseErr := strconv.ParseInt(fields[len(fields)-1], 10, 64)
		return parseErr == nil && avail < limit
	})

	said, ended := kvmTurn(t, e, run.ID, 2, acpmock.PromptRun+"head -c 671088640 /dev/zero > /tmp/big; echo tmp=$?")
	if !ended || !strings.Contains(said, "No space left on device") || !strings.Contains(said, "tmp=1") {
		t.Fatalf("a write to /tmp past the limit printed %q, turn ended %v; want No space left on device and the turn ended", said, ended)
	}
	const commit = "(cd /workspace && head -c 1048576 /dev/urandom > edit.bin && git add edit.bin && " +
		"git -c user.name=Agent -c user.email=agent@localhost commit -qm 'at the limit'); echo commit=$?"
	if said, ended = kvmTurn(t, e, run.ID, 3, acpmock.PromptRun+commit); !ended || !strings.Contains(said, "commit=0") {
		t.Fatalf("a write and a commit in the checkout at the limit printed %q, turn ended %v; want both done", said, ended)
	}
	said, ended = kvmTurn(t, e, run.ID, 4, acpmock.PromptRun+"head -c 671088640 /dev/zero > /workspace/big; echo checkout=$?")
	if !ended || !strings.Contains(said, "No space left on device") || !strings.Contains(said, "checkout=1") {
		t.Fatalf("a write to the checkout past its commit room printed %q, turn ended %v; want No space left on device and the turn ended", said, ended)
	}
	waitFor(t, "the guard's measure at the limit", guarded(func() bool {
		d := e.sched.Sandbox(run.ID).Disk
		return d != nil && d.Bytes >= d.BoundBytes
	}))
	if e.sched.acp.session(run.ID) != sess || e.sched.Sandbox(run.ID).State != protocol.SandboxAwake {
		t.Fatalf("sandbox %+v after the writes; want the same agent in its awake sandbox", e.sched.Sandbox(run.ID))
	}
	if found, findErr := vms.FindByCreationKey(t.Context(), string(run.ID)); findErr != nil || found != cid {
		t.Fatalf("the VM of the session at its limit = %s, %v; want it kept", found, findErr)
	}

	said, ended = kvmTurn(t, e, run.ID, 5, acpmock.PromptRun+"rm -f /tmp/big /workspace/big && head -c 1048576 /dev/zero > /tmp/again; echo again=$?; git -C /workspace log --format=%s")
	if !ended || !strings.Contains(said, "again=0") || !strings.Contains(said, "at the limit") || strings.Contains(said, "wip: ") {
		t.Fatalf("a write to /tmp once the files were deleted, and the log, printed %q, turn ended %v; want it written and only the agent's commit", said, ended)
	}
}
