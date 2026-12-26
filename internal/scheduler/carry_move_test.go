package scheduler

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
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
			e, _, _, _, second := newLoginMoveEnv(t, func(cfg *Config) {
				delete(cfg.Harnesses, "claude")
				cfg.Egress = fakeEgress{}
			})
			startScheduler(t, e.sched)
			<-e.sched.RecoveryReady()
			run := e.launchOwn(t, domain.LaunchTUI)
			e.confine(run.ID, confined)
			e.switchLogin(t, run.ID, second)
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
