package children

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A subsession started, or resumed, after its lead's success report keeps
// the lead out of Finished: review until it ends; then the lead is back in
// it as a standing of its own, announced once, on any server over the
// store.
func TestASuccessWaitsForASubsessionOpenedAfterIt(t *testing.T) {
	for _, resumed := range []bool{false, true} {
		t.Run(fmt.Sprintf("resumed %v", resumed), func(t *testing.T) {
			var path string
			h := newHarnessUsing(t, func(p string) (*store.DB, error) {
				path = p
				return store.Open(p)
			})
			second, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = second.Close() })
			bus, err := events.NewInProc(h.ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			h.svc.cfg.Bus = bus
			h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
			lead := h.run(h.ada.ID, domain.LaunchACP, "lead")
			end := func(child domain.RunID) {
				t.Helper()
				if _, err = h.svc.HandleAgent(h.ctx, lead.ID, protocol.MethodChildCancel, json.RawMessage(`{"run_id":"`+string(child)+`"}`)); err != nil {
					t.Fatalf("cancel %s: %v", child, err)
				}
			}
			var child domain.RunID
			if resumed {
				child = domain.RunID(h.mustStart(lead.ID, protocol.ChildStartParams{Harness: "codex", Task: "review"}).RunID)
				h.settle()
				end(child)
			}
			if _, err = h.db.FinishRunReported(h.ctx, lead.ID, domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil); err != nil {
				t.Fatal(err)
			}
			read := func(db *store.DB) *domain.Run {
				t.Helper()
				r, getErr := db.GetRun(h.ctx, lead.ID)
				if getErr != nil {
					t.Fatal(getErr)
				}
				return r
			}
			reported := read(h.db)
			if !reported.AwaitsReview(false) || reported.Review != domain.ReviewReady {
				t.Fatalf("lead after its success = review %q, open %d; want Finished: review", reported.Review, reported.OpenSubsessions)
			}
			ctx, cancel := context.WithCancel(h.ctx)
			t.Cleanup(cancel)
			sub, err := bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunChildren}}})
			if err != nil {
				t.Fatal(err)
			}
			told := func(want int) {
				t.Helper()
				for timeout := time.After(5 * time.Second); ; {
					select {
					case ev := <-sub.Events():
						if p, ok := ev.Payload.(events.RunChildrenPayload); ok && ev.RunID == lead.ID && p.OpenSubsessions == want {
							return
						}
					case <-timeout:
						t.Fatalf("no run.children event for the lead with %d open", want)
					}
				}
			}
			if resumed {
				if _, err := h.db.UpdateRunStatus(h.ctx, child, domain.RunRunning, "", domain.ActivityWorking, nil, nil); err != nil {
					t.Fatal(err)
				}
				h.svc.statusMoved(h.ctx, events.Event{RunID: child, Payload: events.RunStatusPayload{From: domain.RunCompleted, To: domain.RunRunning}})
			} else {
				child = domain.RunID(h.mustStart(lead.ID, protocol.ChildStartParams{Harness: "codex", Task: "late"}).RunID)
				h.settle()
			}
			told(1)
			for _, db := range []*store.DB{h.db, second} {
				r := read(db)
				if r.AwaitsReview(false) || !r.WaitsForSubsessions(false) || r.OpenSubsessions != 1 || r.Review != domain.ReviewReady {
					t.Fatalf("lead with an open subsession = awaits review %v, open %d, review %q; want it waiting for 1 subsession, its review kept",
						r.AwaitsReview(false), r.OpenSubsessions, r.Review)
				}
			}
			end(child)
			h.svc.statusMoved(h.ctx, events.Event{RunID: child, Payload: events.RunStatusPayload{From: domain.RunRunning, To: domain.RunCompleted}})
			told(0)
			back := read(h.db)
			if !back.AwaitsReview(false) || back.OpenSubsessions != 0 {
				t.Fatalf("lead once its subsession ended = open %d; want Finished: review", back.OpenSubsessions)
			}
			if back.NeedKey() == reported.NeedKey() {
				t.Fatalf("need key back in Finished: review = %q, the same as the first; want a standing of its own, announced again", back.NeedKey())
			}
			if again := read(second); again.NeedKey() != back.NeedKey() || !again.AwaitsReview(false) {
				t.Fatalf("second server's need key = %q, awaits review %v; want %q and Finished: review", again.NeedKey(), again.AwaitsReview(false), back.NeedKey())
			}
		})
	}
}

// A lead waiting for a subsession is told it no longer waits when the
// subsession stops counting without a status event for it: handed to
// another member, or ended while the bus dropped its event.
func TestAWaitingSuccessIsToldWhenItsSubsessionStopsCountingUnseen(t *testing.T) {
	for _, way := range []string{"handed off", "ended unseen", "told once in vain"} {
		t.Run(way, func(t *testing.T) {
			h := newHarness(t)
			inproc, err := events.NewInProc(h.ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			bus := &failingBus{Bus: inproc}
			h.svc.cfg.Bus = bus
			h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
			lead := h.run(h.ada.ID, domain.LaunchACP, "lead")
			if _, err = h.db.FinishRunReported(h.ctx, lead.ID, domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(h.ctx)
			t.Cleanup(cancel)
			sub, err := bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunChildren}}})
			if err != nil {
				t.Fatal(err)
			}
			told := func(want int) {
				t.Helper()
				for timeout := time.After(5 * time.Second); ; {
					select {
					case ev := <-sub.Events():
						if p, ok := ev.Payload.(events.RunChildrenPayload); ok && ev.RunID == lead.ID && p.OpenSubsessions == want {
							return
						}
					case <-timeout:
						t.Fatalf("no run.children event for the lead with %d open", want)
					}
				}
			}
			child := domain.RunID(h.mustStart(lead.ID, protocol.ChildStartParams{Harness: "codex", Task: "late"}).RunID)
			h.settle()
			told(1)
			if way == "handed off" {
				err = h.db.TransferRun(h.ctx, child, h.bob.ID)
			} else {
				now := h.now
				_, err = h.db.UpdateRunStatus(h.ctx, child, domain.RunCompleted, domain.ReportedSuccessReason, "", nil, &now)
			}
			if err != nil {
				t.Fatal(err)
			}
			if way == "told once in vain" {
				bus.fail.Store(true)
				h.svc.reconcile(h.ctx)
				if bus.fail.Load() {
					t.Fatal("the pass published nothing for the lead")
				}
			}
			h.svc.reconcile(h.ctx)
			told(0)
			if r, err := h.db.GetRun(h.ctx, lead.ID); err != nil || !r.AwaitsReview(false) {
				t.Fatalf("lead = %+v, %v; want Finished: review", r, err)
			}
		})
	}
}

// failingBus refuses the one publish asked for while fail is set.
type failingBus struct {
	events.Bus
	fail atomic.Bool
}

func (b *failingBus) Publish(ctx context.Context, e events.Event) (events.Event, error) {
	if b.fail.CompareAndSwap(true, false) {
		return events.Event{}, errors.New("event log write failed")
	}
	return b.Bus.Publish(ctx, e)
}
