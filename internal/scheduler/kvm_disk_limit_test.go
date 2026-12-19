//go:build kvm

package scheduler

import (
	"strconv"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestKVMDiskLimitFailsWritesAndKeepsTheSession has an Enhanced session's
// agent write past its disk limit in a real VM: the write fails with "No
// space left on device", and the session keeps its VM, its agent and its
// turn, with no commit made. Once the files are deleted a write works again.
func TestKVMDiskLimitFailsWritesAndKeepsTheSession(t *testing.T) {
	const limit = 512 << 20
	e, run, cid := kvmEnhancedSession(t, func(cfg *Config) { cfg.RunDiskBytes = limit })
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
	// /tmp keeps no room under a limit smaller than the room kept for a
	// commit, which the guest applies on its own clock.
	waitFor(t, "the guest to apply its budget", func() bool {
		_, out, _, err := e.cfg.Runtime.Exec(t.Context(), cid, []string{"df", "-B1", "--output=avail", "/tmp"}, "")
		fields := strings.Fields(out)
		if err != nil || len(fields) == 0 {
			return false
		}
		avail, err := strconv.ParseInt(fields[len(fields)-1], 10, 64)
		return err == nil && avail < 1<<20
	})

	const fill = "head -c 671088640 /dev/zero > /tmp/big; echo tmp=$?; head -c 671088640 /dev/zero > /workspace/big; echo checkout=$?"
	said, ended := kvmTurn(t, e, run.ID, 2, acpmock.PromptRun+fill)
	if !ended || !strings.Contains(said, "No space left on device") || !strings.Contains(said, "tmp=1") || !strings.Contains(said, "checkout=1") {
		t.Fatalf("the writes past the limit printed %q, turn ended %v; want both refused with No space left on device and the turn ended", said, ended)
	}
	e.sched.guardVMDisks(t.Context())
	e.sched.guardVMDisks(t.Context())
	if e.sched.acp.session(run.ID) != sess || e.sched.Sandbox(run.ID).State != protocol.SandboxAwake {
		t.Fatalf("sandbox %+v after the writes; want the same agent in its awake sandbox", e.sched.Sandbox(run.ID))
	}
	if found, err := e.cfg.Runtime.FindByCreationKey(t.Context(), string(run.ID)); err != nil || found != cid {
		t.Fatalf("the VM of the session at its limit = %s, %v; want it kept", found, err)
	}
	for _, c := range e.git.commitsFor(run.ID) {
		if strings.HasPrefix(c, "wip: ") {
			t.Fatalf("commits %q; want no commit made at the limit", e.git.commitsFor(run.ID))
		}
	}

	said, ended = kvmTurn(t, e, run.ID, 3, acpmock.PromptRun+"rm -f /tmp/big /workspace/big && sync && head -c 1048576 /dev/zero > /workspace/after; echo after=$?")
	if !ended || !strings.Contains(said, "after=0") {
		t.Fatalf("a write once the files were deleted printed %q, turn ended %v; want it written", said, ended)
	}
}
