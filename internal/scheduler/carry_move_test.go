package scheduler

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

// An account move gives the checkouts the origin of the sandbox it starts,
// and says whether the session is carried.
func TestAccountMoveGivesTheStartedSandboxsOrigin(t *testing.T) {
	t.Parallel()
	for _, confined := range []bool{false, true} {
		name := "ordinary"
		if confined {
			name = "confined"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _, notes := newFallbackEnv(t, func(cfg *Config) {
				delete(cfg.Harnesses, "claude")
				cfg.Egress = fakeEgress{}
			})
			e.share(t)
			e.sched.UseUsageFallback(UsageFallback{Usage: claudeUsage{e.owner.ID: 10}, AuthorizationMu: &ctxlock.Mutex{}, Note: notes.post})
			startScheduler(t, e.sched)
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchHeadless)
			if err != nil {
				t.Fatal(err)
			}
			e.waitStoreStatus(t, run.ID, domain.RunRunning)
			<-e.sched.RecoveryReady()
			e.confine(run.ID, confined)
			if _, err = e.bus.Publish(t.Context(), events.Event{WorkspaceID: e.ws.ID, RunID: run.ID, Payload: events.RunUsageLimitPayload{
				Message: "You've hit your session limit · resets 3pm (UTC)", SessionID: "sess-1",
			}}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the usage limit recorded", func() bool {
				sc, scErr := e.sched.readSidecar(run.ID)
				return scErr == nil && sc.UsageLimit != ""
			})
			e.rt.byName(string(run.ID)).exitNow(1)
			e.assertMovedToOwner(t, run.ID, notes)
			e.git.mu.Lock()
			calls, origins, carried := e.git.reorigins, e.git.reopenOrigins, e.git.reopenCarried
			e.git.mu.Unlock()
			switch {
			case !confined && (calls != 1 || carried || origins[e.ws.ID] != e.ws.Origin):
				t.Errorf("an ordinary move: %d calls, carried %v, origins %v; want one, not carried, at the workspace's origin", calls, carried, origins)
			case confined && (calls != 1 || !carried || origins[e.ws.ID] != carry.OriginURL(e.ws.ID)):
				t.Errorf("a confined move: %d calls, carried %v, origins %v; want one, carried, at the endpoint", calls, carried, origins)
			}
		})
	}
}
