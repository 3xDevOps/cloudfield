package workercheck

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// withdrawn takes a withdrawal of the team last assigned as was, and
// returns the target it makes if the address is kept.
func (d *dialer) withdrawn(was DialTarget, epoch, seq int64) DialTarget {
	d.t.Helper()
	envelope := d.order(was.Team.String(), ActionWithdraw, "", epoch, seq)
	if err := d.take(envelope); err != nil {
		d.t.Fatal(err)
	}
	return DialTarget{Team: was.Team, Address: was.Address, Epoch: epoch, Seq: seq, Ref: Reference(envelope), Withdrawn: true}
}

// create asks for session on l under a grant of its own.
func (d *dialer) create(l *Link, session string) error {
	d.t.Helper()
	grant, err := placementv1.Sign(d.s.placement, placementv1.Grant{
		Version: 1, Cell: "c", Worker: "w", Team: l.Team.String(), Controller: l.Controller, Epoch: l.Epoch, Session: session, Kind: "session", Generation: 1,
		Shape: Shape{CPUMillis: 1, MemoryBytes: 1}, EndBy: signed.At(t0.Add(time.Hour)),
		GrantID: fmt.Sprintf("grant%011d", len(session)), IssuedAt: signed.At(t0), CreateBy: signed.At(t0.Add(time.Minute)),
	})
	if err != nil {
		d.t.Fatal(err)
	}
	_, err = d.w.Create(l, grant, ask(session), t0)
	return err
}

// resident gives l's team the sandbox s.
func (d *dialer) resident(l *Link) {
	d.t.Helper()
	if err := d.create(l, "s"); err != nil {
		d.t.Fatal(err)
	}
}

// routes is the routes the store holds.
func (d *dialer) routes() map[string]WithdrawnRoute {
	d.t.Helper()
	state, err := d.store.Load()
	if err != nil {
		d.t.Fatal(err)
	}
	return state.Routes
}

func TestWithdrawnTeamIsDialedForItsResidents(t *testing.T) {
	d := newDialer(t, FileStore{Path: filepath.Join(t.TempDir(), "worker.json")})
	a := d.assign(dialA, "a.example.test:443", 2, 1)
	b := d.assign(dialB, "b.example.test:443", 1, 1)
	la, lb := d.open(a), d.open(b)
	d.resident(la)
	d.resident(lb)

	wa := d.withdrawn(a, 2, 2)
	wantTargets(t, d.w, "a withdrawn with a sandbox here", wa, b)
	assigned(t, d.w, "a withdrawn with a sandbox here", dialB)
	stored := d.stored()
	redialed := d.open(wa)
	if !d.w.Current(la) || !d.w.Current(lb) {
		t.Error("a link was closed by a withdrawal at the same epoch")
	}
	if rec, err := d.w.VM(redialed, "s"); err != nil || rec.Team != dialA {
		t.Errorf("a's sandbox on the new link: %+v, %v", rec, err)
	}
	if err := d.create(redialed, "another"); !errors.Is(err, ErrWithdrawn) {
		t.Errorf("a create on the new link: %v", err)
	}
	if got := d.stored(); got != stored {
		t.Errorf("the new link changed the stored state from\n%s\nto\n%s", stored, got)
	}

	live := []*Link{la, lb, redialed}
	with := func(change func(*DialTarget)) DialTarget {
		target := wa
		change(&target)
		return target
	}
	for what, target := range map[string]DialTarget{
		"the assignment a had":              a,
		"the withdrawal at another address": with(func(x *DialTarget) { x.Address = b.Address }),
		"the withdrawal as an assignment":   with(func(x *DialTarget) { x.Withdrawn = false }),
		"the withdrawal under b's name":     with(func(x *DialTarget) { x.Team = dialB }),
		"the withdrawal at a later epoch":   with(func(x *DialTarget) { x.Epoch = 3 }),
		"the withdrawal under its old ref":  with(func(x *DialTarget) { x.Ref = a.Ref }),
		"the withdrawal under a's number":   with(func(x *DialTarget) { x.Seq = a.Seq }),
	} {
		d.refused(what, ErrTarget, live, func() (*Link, []*Link, error) { return d.dial(target, dialA, target.Epoch) })
	}
	d.refused("b's controller on a's withdrawal", ErrTarget, live, func() (*Link, []*Link, error) { return d.dial(wa, dialB, 2) })
	d.refused("a's certificate with b's host key", ErrHostKey, live, func() (*Link, []*Link, error) {
		return d.w.OpenLinkFor(wa, d.cert(dialA, 2), host(dialB), t0)
	})
	d.refused("a's certificate at a later epoch", ErrStaleEpoch, live, func() (*Link, []*Link, error) { return d.dial(wa, dialA, 3) })
	d.refused("a's certificate at an earlier epoch", ErrStaleEpoch, live, func() (*Link, []*Link, error) { return d.dial(wa, dialA, 1) })

	d.restart()
	wantTargets(t, d.w, "after a restart", wa, b)
	redialed = d.open(wa)
	if _, err := d.w.VM(redialed, "s"); err != nil {
		t.Errorf("a's sandbox after a restart: %v", err)
	}
	if err := d.create(redialed, "another"); !errors.Is(err, ErrWithdrawn) {
		t.Errorf("a create after a restart: %v", err)
	}

	// A withdrawal under a new number keeps the address and is another
	// target.
	again := d.withdrawn(a, 2, 3)
	wantTargets(t, d.w, "a withdrawn again", again, b)
	live = []*Link{redialed, d.open(again)}
	d.refused("the earlier withdrawal", ErrTarget, live, func() (*Link, []*Link, error) { return d.dial(wa, dialA, 2) })

	if err := d.w.Destroy(redialed, "s", 1); err != nil {
		t.Fatal(err)
	}
	wantTargets(t, d.w, "a's last sandbox gone", b)
	d.refused("the withdrawal with no sandbox left", ErrTarget, live, func() (*Link, []*Link, error) { return d.dial(again, dialA, 2) })
}

func TestWithdrawnRouteEnds(t *testing.T) {
	start := func(t *testing.T) (*dialer, DialTarget, *Link) {
		d := newDialer(t, FileStore{Path: filepath.Join(t.TempDir(), "worker.json")})
		a := d.assign(dialA, "a.example.test:443", 1, 1)
		return d, a, d.open(a)
	}
	none := func(t *testing.T, d *dialer, what string, old DialTarget, epoch int64, want ...DialTarget) {
		t.Helper()
		if got := d.routes(); len(got) != 0 {
			t.Errorf("%s: routes kept: %+v", what, got)
		}
		wantTargets(t, d.w, what, want...)
		d.refused(what, ErrTarget, nil, func() (*Link, []*Link, error) { return d.dial(old, dialA, epoch) })
		d.restart()
		wantTargets(t, d.w, what+", after a restart", want...)
		d.refused(what+", after a restart", ErrTarget, nil, func() (*Link, []*Link, error) { return d.dial(old, dialA, epoch) })
	}

	t.Run("no sandbox", func(t *testing.T) {
		d, a, _ := start(t)
		wa := d.withdrawn(a, 1, 2)
		wantTargets(t, d.w, "withdrawn with no sandbox")
		d.refused("withdrawn with no sandbox", ErrTarget, nil, func() (*Link, []*Link, error) { return d.dial(wa, dialA, 1) })
	})
	t.Run("another team's sandbox", func(t *testing.T) {
		d, a, _ := start(t)
		d.resident(d.open(d.assign(dialB, "b.example.test:443", 1, 1)))
		wa := d.withdrawn(a, 1, 2)
		if got := d.w.DialTargets(); len(got) != 1 || got[0].Team != dialB {
			t.Errorf("targets %+v, want b's alone", got)
		}
		d.refused("withdrawn with b's sandbox alone", ErrTarget, nil, func() (*Link, []*Link, error) { return d.dial(wa, dialA, 1) })
	})
	t.Run("withdrawn at a later epoch", func(t *testing.T) {
		d, a, l := start(t)
		d.resident(l)
		wa := d.withdrawn(a, 2, 2)
		none(t, d, "withdrawn at a later epoch", wa, 2)
	})
	t.Run("assignment stored with no reference", func(t *testing.T) {
		d, a, l := start(t)
		d.resident(l)
		d.w.mu.Lock()
		err := d.w.update(func(s *State) { delete(s.ServeRefs, dialA) })
		d.w.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		wa := d.withdrawn(a, 1, 2)
		none(t, d, "assignment stored with no reference", wa, 1)
	})
	t.Run("epoch raised by a certificate", func(t *testing.T) {
		d, a, l := start(t)
		d.resident(l)
		wa := d.withdrawn(a, 1, 2)
		wantTargets(t, d.w, "withdrawn", wa)
		if _, _, err := d.w.OpenLink(d.cert(dialA, 2), host(dialA), t0); err != nil {
			t.Fatal(err)
		}
		none(t, d, "epoch raised by a certificate", wa, 1)
		// A withdrawal at the raised epoch has no assignment at that
		// epoch to keep an address of.
		none(t, d, "withdrawn again at the raised epoch", d.withdrawn(a, 2, 3), 2)
	})
	t.Run("assigned again", func(t *testing.T) {
		d, a, l := start(t)
		d.resident(l)
		wa := d.withdrawn(a, 1, 2)
		wantTargets(t, d.w, "withdrawn", wa)
		again := d.assign(dialA, "elsewhere.example.test:443", 1, 3)
		none(t, d, "assigned again", wa, 1, again)
	})
	t.Run("removed", func(t *testing.T) {
		d, a, l := start(t)
		d.resident(l)
		wa := d.withdrawn(a, 1, 2)
		if got := d.routes()[dialA]; got != (WithdrawnRoute{Address: a.Address, Seq: 2, Ref: wa.Ref}) {
			t.Fatalf("route kept with the withdrawal: %+v", got)
		}
		if err := d.w.Destroy(l, "s", 1); err != nil {
			t.Fatal(err)
		}
		d.remove(dialA, 1, 2)
		none(t, d, "removed", wa, 1)
	})
	t.Run("denied", func(t *testing.T) {
		d, a, l := start(t)
		d.resident(l)
		wa := d.withdrawn(a, 1, 2)
		d.deny(1, DenyList{Teams: []string{dialA}})
		wantTargets(t, d.w, "team denied")
		d.refused("team denied", ErrTarget, nil, func() (*Link, []*Link, error) { return d.dial(wa, dialA, 1) })
		d.deny(2, DenyList{Controllers: []string{placementv1.ControllerName(host(dialA))}})
		wantTargets(t, d.w, "controller denied", wa)
		d.refused("controller denied", ErrDenied, nil, func() (*Link, []*Link, error) { return d.dial(wa, dialA, 1) })
	})
}

// A link dialed under a withdrawal reaches the team's sandbox and starts
// nothing, and does not become a link of the assignment that follows.
func TestLinkDialedUnderAWithdrawalEndsWithTheAssignment(t *testing.T) {
	for what, address := range map[string]string{"the same address": "a.example.test:443", "another address": "elsewhere.example.test:443"} {
		t.Run(what, func(t *testing.T) {
			store := &failingStore{}
			d := newDialer(t, store)
			var closed []*Link
			d.w.cfg.Closed = func(l *Link) { closed = append(closed, l) }
			a := d.assign(dialA, "a.example.test:443", 1, 1)
			first, normal := d.open(a), d.open(a)
			d.resident(first)
			other := d.open(d.assign(dialB, "b.example.test:443", 1, 1))
			d.w.CloseLink(first)
			dialed := d.open(d.withdrawn(a, 1, 2))
			if _, err := d.w.VM(dialed, "s"); err != nil {
				t.Fatalf("the sandbox before the assignment: %v", err)
			}
			if err := d.create(dialed, "before"); !errors.Is(err, ErrWithdrawn) {
				t.Fatalf("a create before the assignment: %v", err)
			}

			store.fail = true
			if err := d.take(d.order(dialA, ActionAssign, address, 1, 3)); err == nil {
				t.Fatal("an assignment was taken without being stored")
			}
			if _, err := d.w.VM(dialed, "s"); err != nil || len(closed) != 0 {
				t.Fatalf("after an assignment that was not stored: %v, closed %v", err, closed)
			}
			store.fail = false
			next := d.assign(dialA, address, 1, 3)

			if !slices.Equal(closed, []*Link{dialed}) || d.w.Current(dialed) {
				t.Errorf("closed %v, want the link dialed under the withdrawal alone", closed)
			}
			if !d.w.Current(normal) || !d.w.Current(other) {
				t.Error("an assignment at the same epoch closed a link opened under an assignment")
			}
			if err := d.create(dialed, "after"); !errors.Is(err, ErrLinkClosed) {
				t.Errorf("a create on the link dialed under the withdrawal: %v", err)
			}
			if _, err := d.w.VM(dialed, "s"); !errors.Is(err, ErrLinkClosed) {
				t.Errorf("the sandbox on the link dialed under the withdrawal: %v", err)
			}
			fresh := d.open(next)
			if _, err := d.w.VM(fresh, "s"); err != nil {
				t.Errorf("the sandbox on a link of the assignment: %v", err)
			}
			if err := d.create(fresh, "after"); err != nil {
				t.Errorf("a create on a link of the assignment: %v", err)
			}
		})
	}
}

// A route is stored with its withdrawal and dropped with what ends it, or
// not at all.
func TestWithdrawnRouteNeedsTheStore(t *testing.T) {
	store := &failingStore{}
	d := newDialer(t, store)
	a := d.assign(dialA, "a.example.test:443", 1, 1)
	l := d.open(a)
	d.resident(l)

	store.fail = true
	if err := d.take(d.order(dialA, ActionWithdraw, "", 1, 2)); err == nil {
		t.Fatal("a withdrawal was taken without being stored")
	}
	wantTargets(t, d.w, "a withdrawal that was not stored", a)
	if got := d.routes(); len(got) != 0 {
		t.Errorf("a withdrawal that was not stored kept a route: %+v", got)
	}
	store.fail = false
	wa := d.withdrawn(a, 1, 2)
	wantTargets(t, d.w, "the withdrawal once the store works", wa)

	store.fail = true
	if _, _, err := d.w.OpenLink(d.cert(dialA, 2), host(dialA), t0); err == nil {
		t.Fatal("an epoch was raised without being stored")
	}
	if err := d.take(d.order(dialA, ActionAssign, "elsewhere.example.test:443", 1, 3)); err == nil {
		t.Fatal("an assignment was taken without being stored")
	}
	if err := d.take(d.order(dialA, ActionWithdraw, "", 1, 3)); err == nil {
		t.Fatal("a second withdrawal was taken without being stored")
	}
	wantTargets(t, d.w, "changes that were not stored", wa)
	if got := d.routes()[dialA]; got != (WithdrawnRoute{Address: a.Address, Seq: 2, Ref: wa.Ref}) {
		t.Errorf("changes that were not stored left the route %+v", got)
	}
	if redialed := d.open(wa); !d.w.Current(l) || !d.w.Current(redialed) {
		t.Error("a link was closed by changes that were not stored")
	}
}

// A withdrawal's target read before its team was assigned anew opens
// nothing after, however the dial and the change interleave.
func TestOpenLinkForWhileAWithdrawnTeamIsAssignedAnew(t *testing.T) {
	d := newDialer(t, &failingStore{})
	a := d.assign(dialA, "a.example.test:443", 1, 1)
	d.resident(d.open(a))
	other := d.assign(dialB, "b.example.test:443", 1, 1)
	kept := d.open(other)
	for epoch := int64(1); epoch < 20; epoch++ {
		target := d.withdrawn(a, epoch, 2*epoch)
		wantTargets(t, d.w, "withdrawn", target, other)
		certificate := d.cert(dialA, epoch)
		opened := make(chan *Link, 16)
		var wg sync.WaitGroup
		for range cap(opened) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if l, _, err := d.w.OpenLinkFor(target, certificate, host(dialA), t0); err == nil {
					opened <- l
				} else if !errors.Is(err, ErrTarget) {
					t.Errorf("a dial to the withdrawal: %v", err)
				}
			}()
		}
		a = d.assign(dialA, a.Address, epoch+1, 2*epoch+1)
		wg.Wait()
		close(opened)
		for l := range opened {
			if d.w.Current(l) {
				t.Fatalf("a link at epoch %d is live with the team at %d", l.Epoch, epoch+1)
			}
		}
		if _, _, err := d.dial(target, dialA, epoch); !errors.Is(err, ErrTarget) {
			t.Fatalf("the withdrawal after the assignment: %v", err)
		}
		d.w.mu.Lock()
		highest, links, routes := d.w.state.Epochs[dialA], len(d.w.links), len(d.w.state.Routes)
		d.w.mu.Unlock()
		if highest != epoch+1 || links != 1 || routes != 0 || !d.w.Current(kept) {
			t.Fatalf("after the assignment at epoch %d: epoch %d, %d live links, %d routes, b's link live %v", epoch+1, highest, links, routes, d.w.Current(kept))
		}
		wantTargets(t, d.w, "assigned anew", a, other)
	}
}
