package scheduler

import (
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// An Enhanced launch handed to another member after its session was
// created, before the launch held its ownership, records only packs of the
// member who got it: no stored pack holds the launcher's rules.
func TestKnowledgeAnEnhancedLaunchStoresOnlyTheNewOwnersPack(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seed := seedKnowledge(t, e.testEnv, h.Service, true)
	to := grace(t, e.testEnv)
	e.git.createHook = func(r domain.RunID) {
		if err := e.db.TransferRun(t.Context(), r, to.ID); err != nil {
			t.Error(err)
		}
	}
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	for _, d := range deliveries(t, e.testEnv, run.ID) {
		if d.Member != to.ID || strings.Contains(d.Body, seed.ruleText) {
			t.Errorf("delivery %d for %q holds %q; want only the new owner's pack", d.ID, d.Member, d.Body)
		}
	}
}
