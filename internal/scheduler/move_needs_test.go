package scheduler

import (
	"context"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"slices"
	"strings"
	"sync/atomic"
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
			e, _, _, _, second := newLoginMoveEnv(t, func(cfg *Config) { delete(cfg.Harnesses, "claude") })
			startScheduler(t, e.sched)
			ctx := t.Context()
			run := e.launchOwn(t, domain.LaunchTUI)
			<-e.sched.RecoveryReady()
			if tc.permission {
				if err := e.sched.ReportAgentState(ctx, run.ID, permissionInput("open")); err != nil {
					t.Fatal(err)
				}
				waitFor(t, "the request to need a member", func() bool {
					row, gerr := e.db.GetRun(ctx, run.ID)
					return gerr == nil && row.Activity == domain.ActivityNeedsYou
				})
			}
			before, err := e.db.GetRun(ctx, run.ID)
			if err != nil {
				t.Fatal(err)
			}
			sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Run: run.ID, Types: []events.Type{events.TypeRunInput}}})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = sub.Close() }()
			e.switchLogin(t, run.ID, second)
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

func TestMoveTakesARequestTheReplacementOpensBeforeItsTerminalAttaches(t *testing.T) {
	t.Parallel()
	for _, runtimeName := range []string{"docker", "vm"} {
		t.Run(runtimeName, func(t *testing.T) {
			t.Parallel()
			testMoveTakesTheReplacementsRequest(t, runtimeName == "vm")
		})
	}
}

func testMoveTakesTheReplacementsRequest(t *testing.T, sameID bool) {
	e, _, _, _, second := newLoginMoveEnv(t, func(cfg *Config) { delete(cfg.Harnesses, "claude") })
	e.rt.mu.Lock()
	e.rt.idByName = sameID
	e.rt.mu.Unlock()
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"}); err != nil {
		t.Fatal(err)
	}
	old := e.rt.byName(string(run.ID)).id
	request := permissionInput("open")
	late := make(chan error, 2)
	var created, destroyed atomic.Bool
	e.rt.createHook = func() {
		if !created.Swap(true) {
			late <- e.sched.ReportAgentState(context.Background(), run.ID, request)
		}
	}
	opened := make(chan error, 1)
	e.rt.mu.Lock()
	e.rt.destroyHook = func(id runtime.ID) {
		if id == old && !destroyed.Swap(true) {
			late <- e.sched.ReportAgentState(context.Background(), run.ID, request)
		}
	}
	e.rt.attachHook = func(ctx context.Context, id runtime.ID) (runtime.Attachment, error) {
		e.rt.mu.Lock()
		e.rt.attachHook = nil
		e.rt.mu.Unlock()
		opened <- e.sched.ReportAgentState(context.Background(), run.ID, request)
		return e.rt.Attach(ctx, id)
	}
	e.rt.mu.Unlock()
	sub, err := e.bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Run: run.ID, Types: []events.Type{events.TypeRunInput}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	e.switchLogin(t, run.ID, second)
	if replacement := e.rt.byName(string(run.ID)).id; (replacement == old) != sameID {
		t.Fatalf("replacement id %q, replaced %q; want them the same only on the VM runtime", replacement, old)
	}
	for range 2 {
		if err := <-late; err == nil || !strings.Contains(err.Error(), "no longer active") {
			t.Fatalf("the replaced container's report during the move: %v, want it refused", err)
		}
	}
	if err := <-opened; err != nil {
		t.Fatalf("the replacement's request before its terminal attached: %v", err)
	}
	waitFor(t, "the move to end", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		entry := e.sched.runs[run.ID]
		return entry != nil && !entry.moving && !entry.finalizing
	})
	want := domain.RunInputRequest{ID: "permission-1", SessionID: "session-1", Kind: "permission"}
	if got := e.sched.PendingInputs(run.ID); !slices.Equal(got, []domain.RunInputRequest{want}) {
		t.Fatalf("open requests after the move = %+v, want the replacement's", got)
	}
	waitFor(t, "the session needing a member", func() bool {
		row, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && row.Activity == domain.ActivityNeedsYou
	})
	// The request is published once, however long it stays open; closing
	// it publishes the list without it.
	if err := e.sched.ReportAgentState(t.Context(), run.ID, permissionInput("close")); err != nil {
		t.Fatal(err)
	}
	published := 0
	for {
		select {
		case ev := <-sub.Events():
			p, ok := ev.Payload.(events.RunInputPayload)
			switch {
			case !ok:
			case slices.Contains(p.PendingInputs, want):
				published++
			case published > 0:
				if published != 1 {
					t.Fatalf("the replacement's request was published %d times, want once", published)
				}
				return
			}
		case <-time.After(waitTimeout):
			t.Fatal("the closed request was not published")
		}
	}
}
