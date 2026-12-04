package scheduler

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// At the live session limit a launch is refused, and so is the relaunch of
// a closed session, before the relaunch changes anything of it.
func TestLiveSessionLimitRefusesLaunchAndRelaunch(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.RunContainerTTL = time.Hour })
	ctx := t.Context()
	closed, _ := e.launchFake(t, "closed")
	if err := e.sched.CloseRun(ctx, closed.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, closed.ID, domain.RunMerged)
	e.launchFake(t, "open")
	if err := e.db.SetMaxLiveSessionsPerMember(ctx, "", 1); err != nil {
		t.Fatal(err)
	}

	const want = "Ada has 1 live session, the limit; close one or ask an admin"
	if _, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "one more", "fake", domain.LaunchTUI); err == nil || err.Error() != want {
		t.Fatalf("Launch at the limit = %v; want %q", err, want)
	}
	if _, err := e.sched.Relaunch(ctx, closed.ID, e.member.ID); err == nil || err.Error() != want {
		t.Fatalf("Relaunch at the limit = %v; want %q", err, want)
	}
	e.sched.mu.Lock()
	relaunched := e.sched.runs[closed.ID].relaunchedAt
	e.sched.mu.Unlock()
	if !relaunched.IsZero() {
		t.Fatalf("the refused relaunch marked the session relaunched at %s", relaunched)
	}
	if r, err := e.db.GetRun(ctx, closed.ID); err != nil || r.Status != domain.RunMerged {
		t.Fatalf("closed session after the refused relaunch = %+v, %v; want it still merged", r, err)
	}

	if err := e.db.SetMaxLiveSessionsPerMember(ctx, "", 2); err != nil {
		t.Fatal(err)
	}
	if r, err := e.sched.Relaunch(ctx, closed.ID, e.member.ID); err != nil || r.Status != domain.RunRunning {
		t.Fatalf("Relaunch under the limit = %+v, %v; want it running", r, err)
	}
}
