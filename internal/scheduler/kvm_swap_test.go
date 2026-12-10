//go:build kvm

package scheduler

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
)

// TestKVMSwapReachesTheSupervisorAsTheSessionUser has the server swap the
// child of a session's supervisor in a real VM, as a mode switch, Resume and
// Start a new conversation do. PID 1 there is the guest helper, which the
// session's user, who runs the swap, may not signal: the swap signals the
// supervisor itself.
func TestKVMSwapReachesTheSupervisorAsTheSessionUser(t *testing.T) {
	e, run, cid := kvmEnhancedSession(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	if code, _, _, err := e.cfg.Runtime.Exec(ctx, cid, []string{"/bin/sh", "-c", "kill -0 1"}, ""); err != nil || code == 0 {
		t.Fatalf("the session's user signals PID 1: exit %d, %v; this test proves nothing where it may", code, err)
	}
	c := e.sched.coordinationSeam()
	if err := c.svc.WriteFiles(run.ID, map[string][]byte{coordtransport.NextCommandName: nextCommand("kvm-swap", "", nil, nil)}); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.swapChild(ctx, cid, "kvm-swap", 0); err != nil {
		t.Fatalf("the swap: %v", err)
	}
	state, err := e.sched.supervisorState(ctx, cid)
	if err != nil || strings.TrimSpace(state) != "kvm-swap shell" {
		t.Fatalf("the supervisor's state after the swap = %q, %v; want the swap's login shell", state, err)
	}
}
