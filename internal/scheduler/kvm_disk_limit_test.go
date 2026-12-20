//go:build kvm

package scheduler

import (
	"errors"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
)

// TestKVMDiskLimitReleasesTheVM has an Enhanced session's agent write more
// to /tmp than its disk limit in a real VM: the guard commits its work and
// removes the VM, and the session stays open, waiting for a person. Writing
// more than the limit releases it whether its sandbox started under the
// limit or over it, with an allowance it then outgrows.
func TestKVMDiskLimitReleasesTheVM(t *testing.T) {
	const limit = 512 << 20
	e, run, _ := kvmEnhancedSession(t, func(cfg *Config) { cfg.RunDiskBytes = limit })
	vms := e.cfg.Runtime.(*vm.Runtime)
	// No test starts the guard's clock, so each wait runs its check.
	guarded := func(cond func() bool) func() bool {
		return func() bool {
			e.sched.guardVMDisks(t.Context())
			return cond()
		}
	}
	waitFor(t, "the guard's first measure of the sandbox", guarded(func() bool { return e.sched.Sandbox(run.ID).Disk != nil }))
	write := acpmock.PromptRun + "echo kept > /workspace/work.txt && head -c 671088640 /dev/urandom > /tmp/big && sync"
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: write}, false, nil); err != nil {
		t.Fatalf("the prompt that fills /tmp: %v", err)
	}
	waitFor(t, "the guard to release the sandbox at its limit", guarded(func() bool {
		return e.sched.Sandbox(run.ID).State == protocol.SandboxNone && e.entryOf(run.ID) != nil
	}))
	if _, err := vms.FindByCreationKey(t.Context(), string(run.ID)); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("the VM of the session at its limit: %v, want it removed", err)
	}
	row, err := e.db.GetRun(t.Context(), run.ID)
	if commits := e.git.commitsFor(run.ID); err != nil || row.Status != domain.RunNeedsAttention || !strings.HasPrefix(row.Reason, domain.DiskLimitReasonPrefix) ||
		len(commits) == 0 || !strings.HasPrefix(commits[len(commits)-1], "wip: ") {
		t.Fatalf("row %+v, %v, commits %q; want the session open for a person at its disk limit and its work committed", row, err, commits)
	}
	if got := e.sched.Sandbox(run.ID); got.ReleasedFor != protocol.ReleasedForDisk {
		t.Fatalf("sandbox %+v, want it removed at its disk limit", got)
	}
}
