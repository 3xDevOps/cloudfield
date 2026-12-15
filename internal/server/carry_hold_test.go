package server

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/cost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

type walkClock struct {
	mu   sync.Mutex
	skew time.Duration
}

func (c *walkClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.skew)
}

func (c *walkClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.skew += d
}

// heardSink hears every need the push path announces, by its key.
type heardSink struct{ needs chan string }

func (s heardSink) Need(_ context.Context, _ *domain.Run, n push.Need) error {
	s.needs <- n.Key
	return nil
}
func (heardSink) Clear(context.Context, domain.RunID) error                  { return nil }
func (heardSink) Notice(context.Context, domain.MemberID, push.Notice) error { return nil }

type noInputs struct{}

func (noInputs) InputState(domain.RunID) ([]domain.RunInputRequest, bool) { return nil, false }

// heldWalk is the push path wired to carry holds as the server wires it,
// with the Assistant's reads faked.
type heldWalk struct {
	t      *testing.T
	ctx    context.Context
	db     *store.DB
	bus    *events.InProc
	costs  *cost.Service
	facts  *carrytest.Holds
	clock  *walkClock
	holder *carry.Holder
	svc    *push.Service
	sink   heardSink
	ada    *domain.Member
	run    *domain.Run
	key    string
}

func newHeldWalk(t *testing.T, facts carrytest.HoldFacts) *heldWalk {
	t.Helper()
	ctx := t.Context()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	bus, err := events.NewInProc(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	costs, err := cost.New(cost.Config{Store: db, Bus: bus})
	if err != nil {
		t.Fatal(err)
	}
	if err = costs.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = costs.Close() })
	w := &heldWalk{t: t, ctx: ctx, db: db, bus: bus, costs: costs, facts: carrytest.NewHolds(facts), clock: &walkClock{},
		sink: heardSink{needs: make(chan string, 16)}}
	ws := &domain.Workspace{Name: "app", BaseBranch: domain.DefaultBaseBranch}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if err = db.SetWorkspaceQuestions(ctx, ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	w.ada = &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(ctx, w.ada); err != nil {
		t.Fatal(err)
	}
	if err = db.GrantWorkspace(ctx, ws.ID, w.ada.ID, ""); err != nil {
		t.Fatal(err)
	}
	w.run = &domain.Run{WorkspaceID: ws.ID, MemberID: w.ada.ID, Task: "ship the release notes", Harness: "codex",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err = db.CreateRun(ctx, w.run); err != nil {
		t.Fatal(err)
	}
	w.start()
	return w
}

// start runs a new push service on the store, as a server start does.
func (w *heldWalk) start() {
	w.t.Helper()
	w.startWith(&carry.Holder{Store: w.db, Wakes: w.facts, Events: w.facts, Passes: w.facts, Now: w.clock.now})
}

// startWith runs a new push service on the store with holder, wired as the
// server wires it.
func (w *heldWalk) startWith(holder *carry.Holder) {
	w.t.Helper()
	w.holder = holder
	svc, err := push.New(push.Config{Store: w.db, Bus: w.bus, Runs: noInputs{}, Budgets: w.costs,
		KeyPath: filepath.Join(w.t.TempDir(), "vapid_key.pem"), Now: w.clock.now, Holds: pushHolds(holder)})
	if err != nil {
		w.t.Fatal(err)
	}
	svc.UseSink(w.sink)
	if err = releaseHoldsAtStart(w.ctx, w.holder, svc); err != nil {
		w.t.Fatal(err)
	}
	if err = svc.Start(w.ctx); err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = svc.Close() })
	w.svc = svc
}

// ask asks a blocking question of the walk's run.
func (w *heldWalk) ask() {
	w.t.Helper()
	q := &store.Question{RunID: w.run.ID, Source: store.QuestionFromAsk, IdempotencyKey: "k1", Text: "Merge #12 now?",
		Options: []store.QuestionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge"}}, Default: "wait",
		Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := w.db.CreateQuestion(w.ctx, q, 0); err != nil {
		w.t.Fatal(err)
	}
	w.key = domain.QuestionNeed(q.ID)
	w.publish()
}

func (w *heldWalk) publish() {
	w.t.Helper()
	if _, err := w.bus.Publish(w.ctx, events.Event{WorkspaceID: w.run.WorkspaceID, RunID: w.run.ID,
		Payload: events.RunQuestionPayload{QuestionID: strings.TrimPrefix(w.key, "question:"), State: protocol.QuestionOpen}}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *heldWalk) pushed() {
	w.t.Helper()
	want := string(w.ada.ID) + "|" + w.key
	select {
	case got := <-w.sink.needs:
		if got != want {
			w.t.Fatalf("pushed %q, want %q", got, want)
		}
	case <-time.After(10 * time.Second):
		w.t.Fatalf("%s was not pushed", w.key)
	}
}

func (w *heldWalk) notPushed() {
	w.t.Helper()
	select {
	case got := <-w.sink.needs:
		w.t.Fatalf("pushed %q while it is held", got)
	case <-time.After(300 * time.Millisecond):
	}
}

func (w *heldWalk) row() *store.CarryHold {
	w.t.Helper()
	h, err := w.db.GetCarryHold(w.ctx, w.ada.ID, w.key)
	if err != nil {
		w.t.Fatalf("hold of %s: %v", w.key, err)
	}
	return h
}

// released checks the need's hold was released for why and its push
// recorded.
func (w *heldWalk) released(why carry.Release) {
	w.t.Helper()
	h := w.row()
	if h.State != store.CarryHoldReleased || h.ReleasedWhy != string(why) {
		w.t.Fatalf("hold = %+v, want released for %s", h, why)
	}
	for deadline := time.Now().Add(5 * time.Second); w.row().PushedAt == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			w.t.Fatal("the push of a released hold was not recorded")
		}
	}
}

// brokenHolds is a carry.HoldStore that fails every call and counts them.
type brokenHolds struct{ calls atomic.Int64 }

func (b *brokenHolds) fail() error {
	b.calls.Add(1)
	return errors.New("the hold store is unavailable")
}

func (b *brokenHolds) QuestionByID(context.Context, string) (*store.Question, error) {
	return nil, b.fail()
}
func (b *brokenHolds) InsertCarryHold(context.Context, *store.CarryHold) error { return b.fail() }
func (b *brokenHolds) GetCarryHold(context.Context, domain.MemberID, string) (*store.CarryHold, error) {
	return nil, b.fail()
}
func (b *brokenHolds) HoldCarryToCap(context.Context, domain.MemberID, string) (bool, error) {
	return false, b.fail()
}
func (b *brokenHolds) ReleaseCarryHolds(context.Context, store.CarryHoldRelease) ([]*store.CarryHold, error) {
	return nil, b.fail()
}
func (b *brokenHolds) MarkCarryHoldPushed(context.Context, domain.MemberID, string, time.Time) error {
	return b.fail()
}
func (b *brokenHolds) CarryHoldOwed(context.Context, domain.MemberID, string) (bool, error) {
	return false, b.fail()
}
func (b *brokenHolds) OwedCarryHoldRuns(context.Context, time.Time) ([]domain.RunID, error) {
	return nil, b.fail()
}
func (b *brokenHolds) DueCarryHolds(context.Context, time.Time, int) ([]*store.CarryHold, error) {
	return nil, b.fail()
}
func (b *brokenHolds) CarriedTreeOf(context.Context, domain.MemberID, domain.RunID) (*store.CarriedTree, error) {
	return nil, b.fail()
}

// With the Assistant's reads unwired, as on a server with
// assistant-carry-answers off, the push path neither reads nor writes a
// hold, and a need announced before a restart is not announced again.
func TestPushWithCarryOffReadsNoHolds(t *testing.T) {
	w := newHeldWalk(t, carrytest.HoldFacts{})
	w.ask()
	w.pushed()
	if err := w.svc.Close(); err != nil {
		t.Fatal(err)
	}
	broken := &brokenHolds{}
	w.startWith(&carry.Holder{Store: broken, Now: w.clock.now})
	w.publish()
	w.notPushed()
	if n := broken.calls.Load(); n != 0 {
		t.Fatalf("the hold store was called %d times", n)
	}
}

// The held push, every way it ends: no later than the claim time with no
// wake, the cap with one, at once on any release, never for a carry
// request or a need the grant could not pass, and once after a restart.
func TestGateWalkHeldPush(t *testing.T) {
	open := carrytest.HoldFacts{Open: true, Pass: true}

	t.Run("held, then pushed at the claim time with no wake", func(t *testing.T) {
		w := newHeldWalk(t, open)
		w.ask()
		w.notPushed()
		h := w.row()
		if h.State != store.CarryHolding || !h.UntilAt.Equal(h.ClaimBy) || h.ClaimBy.Sub(h.AroseAt) != 5*time.Minute {
			t.Fatalf("hold = %+v", h)
		}
		w.clock.advance(5*time.Minute - 10*time.Second)
		w.svc.Recheck(w.run.ID)
		w.notPushed()
		w.clock.advance(10 * time.Second)
		w.svc.Recheck(w.run.ID)
		w.pushed()
		w.released(carry.ReleaseClaimTimeout)
		w.notPushed()
	})

	t.Run("held, then pushed at the cap with a wake started", func(t *testing.T) {
		w := newHeldWalk(t, open)
		w.ask()
		w.notPushed()
		if err := w.holder.WakePrompted(w.ctx, w.ada.ID, w.key); err != nil {
			t.Fatal(err)
		}
		w.clock.advance(5 * time.Minute)
		w.svc.Recheck(w.run.ID)
		w.notPushed()
		w.clock.advance(10 * time.Minute)
		w.svc.Recheck(w.run.ID)
		w.pushed()
		w.released(carry.ReleaseCap)
	})

	for _, why := range []carry.Release{carry.ReleaseWakeCode, carry.ReleaseWakeEnded, carry.ReleaseWakeFailed,
		carry.ReleaseWakeStopped, carry.ReleaseWakeCancelled, carry.ReleaseWakeOverBudget, carry.ReleaseWakeSkipped,
		carry.ReleaseCarryChanged, carry.ReleaseAuthorityChanged, carry.ReleaseController} {
		t.Run(fmt.Sprintf("released early: %s", why), func(t *testing.T) {
			w := newHeldWalk(t, open)
			w.ask()
			w.notPushed()
			var err error
			if why == carry.ReleaseCarryChanged {
				err = w.holder.ReleaseHeldTree(w.ctx, w.ada.ID, w.run.ID, why)
			} else {
				err = w.holder.ReleaseHeld(w.ctx, carry.Need{Member: w.ada.ID, Key: w.key}, why, "wake: the agent exited")
			}
			if err != nil {
				t.Fatal(err)
			}
			w.pushed()
			w.released(why)
		})
	}

	t.Run("released at the next recheck once the tree is no longer carried", func(t *testing.T) {
		w := newHeldWalk(t, open)
		mark := func(state string, version int) {
			t.Helper()
			if _, err := w.db.SetCarriedTree(w.ctx, store.CarryWrite{Member: w.ada.ID, Run: w.run.ID, To: state,
				Source: store.CarrySourcePerson, Device: "dev-laptop", Version: version, At: time.Now()}); err != nil {
				t.Fatal(err)
			}
		}
		mark(store.CarriedCarried, 0)
		w.ask()
		w.notPushed()
		mark(store.CarriedTakenOver, 1)
		if h := w.row(); h.State != store.CarryHolding {
			t.Fatalf("hold after the mark changed with no release = %+v, want still holding", h)
		}
		w.svc.Recheck(w.run.ID)
		w.pushed()
		w.released(carry.ReleaseCarryChanged)
	})

	t.Run("a carry request is never held", func(t *testing.T) {
		w := newHeldWalk(t, open)
		request := &domain.RunInputRequest{ID: carry.RequestPrefix + "x1", SessionID: domain.CarrySessionID, Kind: "permission"}
		need := push.HeldNeed{Key: domain.InputNeed(w.run.ID, request.ID), Request: request}
		until, err := carryHolds{w.holder}.Hold(w.ctx, w.ada.ID, w.run, need)
		if err != nil || !until.IsZero() {
			t.Fatalf("Hold of a carry request = %v, %v", until, err)
		}
		if _, err = w.db.GetCarryHold(w.ctx, w.ada.ID, need.Key); err == nil {
			t.Fatal("a carry request has a hold row")
		}
	})

	t.Run("a need the grant could not pass is pushed at once", func(t *testing.T) {
		w := newHeldWalk(t, carrytest.HoldFacts{Open: true, Code: "person_only"})
		w.ask()
		w.pushed()
		if _, err := w.db.GetCarryHold(w.ctx, w.ada.ID, w.key); err == nil {
			t.Fatal("a need the grant could not pass has a hold row")
		}
	})

	t.Run("a restart releases the hold and pushes it once, with no other event", func(t *testing.T) {
		w := newHeldWalk(t, open)
		w.ask()
		w.notPushed()
		if err := w.svc.Close(); err != nil {
			t.Fatal(err)
		}
		w.start()
		w.pushed()
		w.released(carry.ReleaseRestart)
		w.publish()
		w.notPushed()
	})
}
