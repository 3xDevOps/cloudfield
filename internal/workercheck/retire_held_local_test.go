package workercheck

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// localWorld is a held world whose order to retire run-1 was bound and
// then cut short by a move that failed, on a worker that started again.
type localWorld struct {
	*heldWorld
	envelope string
	// finished is each VM the worker asked to have its move finished, and
	// unmoved what answers each such ask.
	finished []HeldVM
	unmoved  error
}

func newLocalWorld(t *testing.T) *localWorld {
	t.Helper()
	h := newHeldWorld(t, nil)
	l := &localWorld{heldWorld: h, envelope: h.order(nil)}
	h.aside = errors.New("the machine stopped")
	if _, err := h.retire(l.envelope); !errors.Is(err, ErrNotRetired) {
		t.Fatal(err)
	}
	h.aside = nil
	h.start()
	return l
}

// finish has the worker end by itself what is bound to team.
func (l *localWorld) finish(team teamkey.Key) (HeldVM, error) {
	return l.w.FinishHeldVM(context.Background(), team, l.now, func(context.Context, HeldVM) error { return l.unready }, func(_ context.Context, vm HeldVM) error {
		l.finished = append(l.finished, vm)
		return l.unmoved
	})
}

// rewrite changes what the worker's file holds and starts the worker over
// it.
func (l *localWorld) rewrite(change func(*State)) {
	l.t.Helper()
	state := l.state()
	change(&state)
	if err := l.store.Save(state); err != nil {
		l.t.Fatal(err)
	}
	l.start()
}

// An order is bound with its signed envelope before anything moves. The
// worker finishes it by itself long after the order's end, for the same
// place aside, once and alone, and then has nothing left to finish. The
// order delivered from its end on is refused all the while, and delivered
// before its end it does nothing more.
func TestABoundRetirementIsFinishedByTheWorkerAfterItsOrderEnded(t *testing.T) {
	h := newHeldWorld(t, nil)
	envelope := h.order(nil)
	h.during = func() {
		if bound := h.state().Retiring[heldTeam]; bound.Envelope != envelope || bound.OrderID != "retire-1" || !bound.BoundAt.Equal(t0) {
			t.Errorf("the VM is moved with %+v stored of its order", bound)
		}
	}
	h.aside = errors.New("the machine stopped")
	if _, err := h.retire(envelope); !errors.Is(err, ErrNotRetired) {
		t.Fatal(err)
	}
	h.aside, h.during = nil, nil
	h.start()
	l := &localWorld{heldWorld: h, envelope: envelope}
	if teams := l.w.HeldRetirements(); !slices.Equal(teams, []teamkey.Key{heldTeam}) {
		t.Fatalf("the teams with an order bound: %v", teams)
	}
	bound := l.state().Retiring[heldTeam]

	l.now = t0.Add(48 * time.Hour)
	if _, err := l.retire(envelope); !errors.Is(err, ErrExpired) {
		t.Fatalf("the bound order delivered after its end: %v", err)
	}
	vm, err := l.finish(heldTeam)
	if err != nil {
		t.Fatal(err)
	}
	if want := l.asked[0]; vm != want || !slices.Equal(l.finished, []HeldVM{want}) || len(l.asked) != 1 {
		t.Fatalf("the VM finished is %+v, asked as %+v, moved anew as %+v; want %+v once", vm, l.finished, l.asked[1:], want)
	}
	state := l.state()
	if len(state.Retiring) != 0 || recorded(state.VMs, heldTeam, "run-1") || !recorded(state.Ended, heldTeam, "run-1") ||
		len(state.VMs) != 3 || len(state.Ended) != 1 || state.Generations[heldTeam+"/run-1"] != 2 {
		t.Errorf("after the finish: bound %+v, records %+v, ended %+v", state.Retiring, state.VMs, state.Ended)
	}
	if digest, done := state.Orders["retire-1"]; !done || digest != bound.Digest {
		t.Error("the order is not written down as the one that was bound")
	}

	after := l.stored()
	for _, when := range []string{"again", "after a restart"} {
		if _, err = l.finish(heldTeam); !errors.Is(err, ErrNotBegun) {
			t.Errorf("the finish %s: %v", when, err)
		}
		l.start()
	}
	if len(l.w.HeldRetirements()) != 0 || len(l.finished) != 1 || !bytes.Equal(l.stored(), after) {
		t.Errorf("a finish with nothing bound asked %d times or wrote the file", len(l.finished))
	}
	if _, err = l.retire(envelope); !errors.Is(err, ErrExpired) {
		t.Errorf("the finished order delivered after its end: %v", err)
	}
	l.now = t0
	if _, err = l.retire(envelope); err != nil || len(l.asked) != 1 || !bytes.Equal(l.stored(), after) {
		t.Errorf("the finished order delivered before its end: %v, moved %d times", err, len(l.asked))
	}
}

// A finish that finds no move proven, or a machine that is not fit,
// leaves the order bound and the file as it was, whatever the error
// wraps, across two restarts. No other order is taken for the team
// meanwhile, and the finish goes through once the move is proven.
func TestAFinishWithNoMoveProvenLeavesTheOrderBoundAcrossRestarts(t *testing.T) {
	l := newLocalWorld(t)
	before := l.stored()
	l.now = t0.Add(2 * time.Hour)
	for _, when := range []string{"after the first restart", "after the second restart"} {
		l.unmoved = fmt.Errorf("%w: the VM is not proven moved", ErrNothingMoved)
		if _, err := l.finish(heldTeam); !errors.Is(err, ErrNotRetired) || !errors.Is(err, l.unmoved) {
			t.Fatalf("%s, a finish with no move proven: %v", when, err)
		}
		l.unready, l.unmoved = errors.New("the team's VMs are not frozen"), nil
		if _, err := l.finish(heldTeam); !errors.Is(err, ErrNotRetired) || !errors.Is(err, l.unready) {
			t.Fatalf("%s, a finish on a machine that is not fit: %v", when, err)
		}
		l.unready = nil
		if !bytes.Equal(l.stored(), before) {
			t.Fatalf("%s: a finish that failed wrote the file", when)
		}
		l.start()
	}
	if len(l.finished) != 2 || len(l.asked) != 1 {
		t.Fatalf("the move was asked to be finished %d times and begun %d times", len(l.finished), len(l.asked))
	}
	other := l.order(func(o *RetireHeldVMOrder) {
		o.OrderID, o.Session, o.Generation = "retire-2", "run-2", 1
		o.IssuedAt, o.NotAfter = signed.At(l.now), signed.At(l.now.Add(time.Hour))
	})
	if _, err := l.retire(other); !errors.Is(err, ErrRetiring) {
		t.Errorf("another order for the team while one is bound: %v", err)
	}
	if _, err := l.finish(heldTeam); err != nil {
		t.Fatalf("the finish once the move is proven: %v", err)
	}
	if state := l.state(); len(state.Retiring) != 0 || recorded(state.VMs, heldTeam, "run-1") || len(l.asked) != 1 {
		t.Errorf("after the finish: bound %+v, records %+v", state.Retiring, state.VMs)
	}
	if _, err := l.retire(other); err != nil {
		t.Errorf("the team's other held VM, once the first is retired: %v", err)
	}
}

// What is stored of a bound order is verified again before anything is
// finished: an envelope that is missing, forged, another order or another
// machine's, progress that is not that order's, and anything the order
// counts on that no longer holds, are refused, ask for nothing and write
// nothing.
func TestAFinishIsRefusedUnlessWhatIsStoredIsTheOrderAndStillHolds(t *testing.T) {
	bound := func(change func(l *localWorld, r *HeldRetirement)) func(*localWorld, *State) {
		return func(l *localWorld, s *State) {
			r := s.Retiring[heldTeam]
			change(l, &r)
			s.Retiring[heldTeam] = r
		}
	}
	resigned := func(key func(*localWorld) ed25519.PrivateKey, change func(*RetireHeldVMOrder)) func(*localWorld, *State) {
		return bound(func(l *localWorld, r *HeldRetirement) {
			o := RetireHeldVMOrder{
				Version: 1, Operator: "o", CellID: "c", WorkerID: "w", OrderID: "retire-1", Action: ActionRetireHeldVM, TeamID: heldTeam, Epoch: 2,
				WithdrawalSeq: 3, Session: "run-1", Generation: 2, CreateID: "create0000000001", AdmissionEpoch: 1, CurrentController: currentController,
				Actor: "operator-7", IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
			}
			change(&o)
			r.Envelope = checktest.Sign(key(l), signed.MachineOrder, o)
			r.Digest = sha256.Sum256([]byte(r.Envelope))
		})
	}
	placement := func(l *localWorld) ed25519.PrivateKey { return l.s.placement }
	type refusal struct {
		name  string
		state func(*localWorld, *State)
		world func(*localWorld)
		team  teamkey.Key
		want  error
	}
	cases := []refusal{
		{name: "no envelope kept", state: bound(func(_ *localWorld, r *HeldRetirement) { r.Envelope = "" }), want: ErrNotBegun},
		{name: "another team", team: otherTeam, want: ErrNotBegun},
		{name: "an envelope signed by a key that is not trusted", state: resigned(func(l *localWorld) ed25519.PrivateKey { return l.s.identity }, func(*RetireHeldVMOrder) {}), want: ErrDocument},
		{name: "no key configured", world: func(l *localWorld) {
			l.w.cfg.Placement = func(time.Time) []ed25519.PublicKey { return nil }
		}, want: ErrDocument},
		{name: "another signed order under the stored digest", state: bound(func(l *localWorld, r *HeldRetirement) {
			r.Envelope = l.order(func(o *RetireHeldVMOrder) { o.Actor = "operator-8" })
		}), want: ErrConflict},
		{name: "a digest edited", state: bound(func(_ *localWorld, r *HeldRetirement) { r.Digest[0] ^= 1 }), want: ErrConflict},
		{name: "an order id edited", state: bound(func(_ *localWorld, r *HeldRetirement) { r.OrderID = "retire-2" }), want: ErrConflict},
		{name: "a session edited", state: bound(func(_ *localWorld, r *HeldRetirement) { r.Session = "run-2" }), want: ErrConflict},
		{name: "a generation edited", state: bound(func(_ *localWorld, r *HeldRetirement) { r.Generation = 1 }), want: ErrConflict},
		{name: "a create edited", state: bound(func(_ *localWorld, r *HeldRetirement) { r.CreateID = "create0000000002" }), want: ErrConflict},
		{name: "no controller stored", state: bound(func(_ *localWorld, r *HeldRetirement) { r.Controller = "" }), want: ErrConflict},
		{name: "another controller stored", state: bound(func(_ *localWorld, r *HeldRetirement) { r.Controller = currentController }), want: ErrUncertain},
		{name: "no time of binding stored", state: bound(func(_ *localWorld, r *HeldRetirement) { r.BoundAt = time.Time{} }), want: ErrConflict},
		{name: "an order stored as bound at its end", state: bound(func(_ *localWorld, r *HeldRetirement) { r.BoundAt = t0.Add(time.Hour) }), want: ErrConflict},
		{name: "an order stored as bound before it was issued", state: bound(func(_ *localWorld, r *HeldRetirement) { r.BoundAt = t0.Add(-time.Hour) }), want: ErrConflict},
		{name: "a clock before the order was bound", state: bound(func(_ *localWorld, r *HeldRetirement) { r.BoundAt = t0.Add(30 * time.Minute) }), world: func(l *localWorld) {
			l.now = t0.Add(time.Minute)
		}, want: ErrNotYetValid},
		{name: "an order stored under another team", state: func(_ *localWorld, s *State) {
			s.Retiring[otherTeam] = s.Retiring[heldTeam]
			delete(s.Retiring, heldTeam)
		}, team: otherTeam, want: ErrConflict},
		{name: "an order for another machine", state: resigned(placement, func(o *RetireHeldVMOrder) { o.WorkerID = "w2" }), want: ErrScope},
		{name: "an order that is no retirement", state: resigned(placement, func(o *RetireHeldVMOrder) { o.Action = ActionRemoveTeam }), want: ErrDocument},
		{name: "an order written down as carried out", state: func(_ *localWorld, s *State) {
			s.Orders = map[string][32]byte{"retire-1": s.Retiring[heldTeam].Digest}
		}, want: ErrConflict},
		{name: "a clock before the order was issued", world: func(l *localWorld) { l.now = t0.Add(-time.Hour) }, want: ErrNotYetValid},
		{name: "another withdrawal held", state: func(_ *localWorld, s *State) {
			o := s.Serve[heldTeam]
			o.Seq = 4
			s.Serve[heldTeam] = o
		}, want: ErrStale},
		{name: "a team assigned again", state: func(_ *localWorld, s *State) {
			o := s.Serve[heldTeam]
			o.Action, o.Seq, o.Address = ActionAssign, 4, "a:1"
			s.Serve[heldTeam] = o
		}, want: ErrStale},
		{name: "a team removed", state: func(_ *localWorld, s *State) { s.Removed = map[string]string{heldTeam: "remove-1"} }, want: ErrStale},
		{name: "an epoch raised", state: func(_ *localWorld, s *State) { s.Epochs[heldTeam] = 3 }, want: ErrStale},
		{name: "a link of the team open", world: func(l *localWorld) {
			l.w.links[&Link{Team: heldTeam, Controller: currentController, Epoch: 2}] = struct{}{}
		}, want: ErrLinked},
		{name: "the last link of the first key", state: func(_ *localWorld, s *State) {
			s.Inventory.Linked[heldTeam] = LinkSeen{Controller: firstController, Epoch: 2}
		}, want: ErrUncertain},
		{name: "no record of the session", state: func(_ *localWorld, s *State) { s.VMs = s.VMs[1:] }, want: ErrNoSuchSession},
		{name: "two records of the session", state: func(_ *localWorld, s *State) {
			s.VMs = append(s.VMs, heldRecord(heldTeam, "run-1", currentController, 3, 2))
		}, want: ErrUncertain},
		{name: "a record of another generation", state: func(_ *localWorld, s *State) { s.VMs[0].Generation = 3 }, want: ErrGeneration},
		{name: "a record of another create", state: func(_ *localWorld, s *State) { s.VMs[0].Grant = "create0000000002" }, want: ErrGrant},
		{name: "a record of another admission epoch", state: func(_ *localWorld, s *State) { s.VMs[0].Admission.Epoch = 2 }, want: ErrGrant},
		{name: "a record its own controller reclaimed", state: func(_ *localWorld, s *State) { s.VMs[0].OwnEpoch = 2 }, want: ErrCurrentKey},
		{name: "a record of the current controller", state: func(_ *localWorld, s *State) { s.VMs[0].Controller = currentController }, want: ErrCurrentKey},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := newLocalWorld(t)
			l.now = t0.Add(2 * time.Hour)
			if c.state != nil {
				l.rewrite(func(s *State) { c.state(l, s) })
			}
			if c.world != nil {
				c.world(l)
			}
			team := c.team
			if team == "" {
				team = heldTeam
			}
			before := l.stored()
			vm, err := l.finish(team)
			if !errors.Is(err, c.want) {
				t.Errorf("the finish: %+v, %v; want %v", vm, err, c.want)
			}
			if len(l.finished) != 0 || len(l.asked) != 1 || !bytes.Equal(l.stored(), before) {
				t.Errorf("a refused finish asked %d times, moved %d times or wrote the file", len(l.finished), len(l.asked)-1)
			}
		})
	}
}

// A stored order rewritten whole as another signed order of the same VM
// names another place aside than the one the first order's move went to:
// the move that happened is no evidence for it.
func TestAStoredOrderRewrittenWholeNamesAnotherPlaceAside(t *testing.T) {
	l := newLocalWorld(t)
	other := l.order(func(o *RetireHeldVMOrder) { o.OrderID = "retire-2" })
	l.rewrite(func(s *State) {
		r := s.Retiring[heldTeam]
		r.OrderID, r.Envelope, r.Digest = "retire-2", other, sha256.Sum256([]byte(other))
		s.Retiring[heldTeam] = r
	})
	before := l.stored()
	l.now, l.unmoved = t0.Add(2*time.Hour), errors.New("no VM is proven moved under that name")
	vm, err := l.finish(heldTeam)
	if !errors.Is(err, ErrNotRetired) || len(l.finished) != 1 || !quarantineName.MatchString(vm.Quarantine) || vm.Quarantine == l.asked[0].Quarantine {
		t.Fatalf("the finish of a rewritten order: %+v, %v; the first order moved the VM to %s", vm, err, l.asked[0].Quarantine)
	}
	if !bytes.Equal(l.stored(), before) {
		t.Error("a finish with no move proven wrote the file")
	}
}

// cutStore is a worker's file that refuses every save while cut is set.
type cutStore struct {
	FileStore
	cut error
}

func (c *cutStore) Save(s State) error {
	if c.cut != nil {
		return c.cut
	}
	return c.FileStore.Save(s)
}

// A machine that stops once the move is finished and before the record
// is ended leaves the order bound and the record standing. After another
// start the same finish ends it, for the same place aside.
func TestAFinishCutBeforeTheRecordEndsIsFinishedAfterAnotherStart(t *testing.T) {
	l := newLocalWorld(t)
	l.now = t0.Add(2 * time.Hour)
	store := &cutStore{FileStore: l.store, cut: errors.New("the machine stopped")}
	cfg := l.s.config(store)
	cfg.InventoryClock = func() time.Time { return t0 }
	w, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	l.w = w
	before := l.stored()
	if _, err = l.finish(heldTeam); !errors.Is(err, store.cut) || len(l.finished) != 1 || !bytes.Equal(l.stored(), before) {
		t.Fatalf("a finish whose end was not stored: %v, asked %d times", err, len(l.finished))
	}
	if !slices.Equal(l.w.HeldRetirements(), []teamkey.Key{heldTeam}) {
		t.Fatal("a finish whose end was not stored left the order unbound")
	}
	beforeRetry, err := l.w.CaptureInventory(0, l.now)
	if err != nil || beforeRetry.Cursor != 0 || len(beforeRetry.Snapshot.Events) != 0 || len(beforeRetry.Snapshot.Holdings) != 4 {
		t.Fatalf("inventory before retry: %+v, %v", beforeRetry, err)
	}
	l.start()
	if _, err = l.finish(heldTeam); err != nil {
		t.Fatalf("the finish after another start: %v", err)
	}
	if len(l.finished) != 2 || l.finished[0] != l.finished[1] || l.finished[0] != l.asked[0] || len(l.asked) != 1 {
		t.Errorf("the move was finished as %+v, after it began as %+v", l.finished, l.asked)
	}
	if state := l.state(); len(state.Retiring) != 0 || recorded(state.VMs, heldTeam, "run-1") || !recorded(state.Ended, heldTeam, "run-1") {
		t.Errorf("after the finish: bound %+v, records %+v", state.Retiring, state.VMs)
	}
	l.start()
	if _, err = l.finish(heldTeam); !errors.Is(err, ErrNotBegun) || len(l.finished) != 2 {
		t.Fatalf("repeat finish: %v, asked %d times", err, len(l.finished))
	}
	after, err := l.w.CaptureInventory(0, l.now)
	if err != nil || after.Cursor != 1 || len(after.Snapshot.Events) != 1 || len(after.Snapshot.Holdings) != 3 {
		t.Fatalf("inventory after restart: %+v, %v", after, err)
	}
	if e := after.Snapshot.Events[0]; e.Type != inventoryv1.EventEnd || e.Team != heldTeam || e.Session != "run-1" || e.Generation != 2 || e.Epoch != 1 {
		t.Errorf("end event: %+v", e)
	}
}
