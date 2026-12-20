package scheduler

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

// A Background run moved to another account on its usage limit leaves the
// old container's requests behind. Its row ends the move matching the new
// container's: a row that needed a member only for a request no longer
// does, and one with nothing to change keeps its status_seq.
func TestAMoveEndsWithTheRowOfTheNewContainersRequests(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		permission bool
	}{{"request open", true}, {"no request", false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, _, notes := newFallbackEnv(t, func(cfg *Config) { delete(cfg.Harnesses, "claude") })
			e.share(t)
			startScheduler(t, e.sched)
			ctx := t.Context()
			run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchHeadless)
			if err != nil {
				t.Fatal(err)
			}
			e.waitStoreStatus(t, run.ID, domain.RunRunning)
			<-e.sched.RecoveryReady()
			if tc.permission {
				if err = e.sched.ReportAgentState(ctx, run.ID, permissionInput("open")); err != nil {
					t.Fatal(err)
				}
				waitFor(t, "the request to need a member", func() bool {
					row, gerr := e.db.GetRun(ctx, run.ID)
					return gerr == nil && row.Activity == domain.ActivityNeedsYou
				})
			}
			if _, err = e.bus.Publish(ctx, events.Event{WorkspaceID: e.ws.ID, RunID: run.ID, Payload: events.RunUsageLimitPayload{
				Message: "You've hit your session limit · resets 3pm (UTC)", SessionID: "sess-1",
			}}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the usage limit recorded", func() bool {
				sc, scErr := e.sched.readSidecar(run.ID)
				return scErr == nil && sc.UsageLimit != ""
			})
			before, err := e.db.GetRun(ctx, run.ID)
			if err != nil {
				t.Fatal(err)
			}
			sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Run: run.ID, Types: []events.Type{events.TypeRunInput}}})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = sub.Close() }()
			e.rt.byName(string(run.ID)).exitNow(1)
			e.assertMovedToOwner(t, run.ID, notes)
			waitFor(t, "the move to end", func() bool {
				e.sched.mu.Lock()
				defer e.sched.mu.Unlock()
				entry := e.sched.runs[run.ID]
				return entry != nil && !entry.moving && !entry.finalizing
			})
			after, err := e.db.GetRun(ctx, run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if inputs, held := e.sched.InputState(run.ID); len(inputs) != 0 || held {
				t.Fatalf("after the move: inputs %v, held %v; want none and not held", inputs, held)
			}
			if after.Status != domain.RunRunning || after.Activity != domain.ActivityWorking {
				t.Fatalf("row after the move = %s/%s, want running/working: the old container's request is gone", after.Status, after.Activity)
			}
			if !tc.permission && after.StatusSeq != before.StatusSeq {
				t.Fatalf("status_seq %d -> %d with an unchanged row", before.StatusSeq, after.StatusSeq)
			}
			// A reader that cleared the run's needs during the move reads it
			// again, though its row did not change.
			for {
				select {
				case ev := <-sub.Events():
					if p, ok := ev.Payload.(events.RunInputPayload); ok && len(p.PendingInputs) == 0 {
						return
					}
				case <-time.After(waitTimeout):
					t.Fatal("the moved session was not published again")
				}
			}
		})
	}
}
