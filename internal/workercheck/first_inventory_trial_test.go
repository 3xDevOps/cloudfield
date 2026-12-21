//go:build inventorytrial

package workercheck

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	inventoryv1 "github.com/3xDevOps/cloudfield/wire/inventory/v1"
	limitsv1 "github.com/3xDevOps/cloudfield/wire/limits/v1"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// firstWorld is a worker started on a new file with one assignment and
// one dialed link, and the scope its starter holds of them.
type firstWorld struct {
	d     *dialer
	scope FirstInventoryScope
	// asked is the enrolment the capture is asked under.
	asked inventoryv1.Enrolment
}

func newFirstWorld(t *testing.T) *firstWorld {
	t.Helper()
	d := newDialer(t, FileStore{Path: filepath.Join(t.TempDir(), "worker.json")})
	target := d.assign(dialA, "a:1", 1, 1)
	enrolment := inventoryv1.Enrolment{Operator: "o", Cell: "c", Worker: "w", Certificate: inventoryv1.CertificateDigest("machine certificate")}
	return &firstWorld{d: d, asked: enrolment, scope: FirstInventoryScope{
		Enrolment:  enrolment,
		Order:      target,
		Controller: placementv1.ControllerName(host(dialA)),
		Link:       d.open(target),
		Start:      FirstStart{Store: d.store.(FileStore), NewStorage: true, NoVMFiles: true, Gated: true},
	}}
}

// refused captures, which must be refused with want, return nothing and
// leave the stored state as it was.
func (f *firstWorld) refused(ctx context.Context, what string, want error) {
	f.d.t.Helper()
	stored := f.d.stored()
	got, at, cursor, err := f.d.w.FirstInventory(ctx, f.asked, f.scope)
	if !errors.Is(err, want) || !reflect.DeepEqual(got, inventoryv1.Snapshot{}) || !at.IsZero() || cursor != 0 {
		f.d.t.Errorf("%s: snapshot %+v at %s, cursor %d, error %v, want %v", what, got, at, cursor, err, want)
	}
	if now := f.d.stored(); now != stored {
		f.d.t.Errorf("%s: stored state changed from\n%s\nto\n%s", what, stored, now)
	}
}

// hold stores change as the worker stores what it takes.
func (f *firstWorld) hold(change func(*State)) {
	f.d.t.Helper()
	f.d.w.mu.Lock()
	defer f.d.w.mu.Unlock()
	if err := f.d.w.update(change); err != nil {
		f.d.t.Fatal(err)
	}
}

func TestFirstInventoryOfANewWorker(t *testing.T) {
	f := newFirstWorld(t)
	want := inventoryv1.Snapshot{
		Version:  1,
		Links:    []inventoryv1.Link{{Team: dialA, Controller: placementv1.ControllerName(host(dialA)), Epoch: 1, State: inventoryv1.LinkUp}},
		Holdings: []inventoryv1.Holding{},
		Leases:   []inventoryv1.LeaseSeen{},
		Events:   []inventoryv1.Event{},
	}
	captured := func(what string) {
		t.Helper()
		stored, before := f.d.stored(), time.Now().UTC().Truncate(time.Second)
		got, at, cursor, err := f.d.w.FirstInventory(context.Background(), f.asked, f.scope)
		if err != nil || cursor != 0 || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: snapshot %+v, cursor %d, error %v, want %+v at 0", what, got, cursor, err, want)
		}
		if at.Location() != time.UTC || !at.Equal(at.Truncate(time.Second)) || at.Before(before) || at.After(time.Now()) {
			t.Errorf("%s: captured at %s, want a whole second in UTC between %s and now", what, at, before)
		}
		if now := f.d.stored(); now != stored {
			t.Errorf("%s: stored state changed from\n%s\nto\n%s", what, stored, now)
		}
	}
	captured("a new worker")

	// The team's own limits and a deny list that names others are no
	// history of work.
	limitsKey := seeded(7)
	limits := checktest.Sign(limitsKey, signed.Limits, limitsv1.Document{
		Version: 1, MinReader: 1, Operator: "o", TeamID: dialA, Seq: 1, IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
		Limits: operator.Limits{VCPUs: 2},
	})
	if err := f.d.w.ApplyPolicy(context.Background(), "o", "c", string(signed.Limits), limits, public(limitsKey), t0); err != nil {
		t.Fatal(err)
	}
	f.d.deny(1, DenyList{Workers: []string{"x"}, Teams: []string{dialB}})
	captured("with its team's limits and a deny list of others")
}

func TestFirstInventoryRefusals(t *testing.T) {
	for _, c := range []struct {
		name   string
		want   error
		change func(f *firstWorld)
	}{
		{"an enrolment under another certificate than the scope's", ErrScope, func(f *firstWorld) {
			f.asked.Certificate = inventoryv1.CertificateDigest("renewed")
		}},
		{"another worker's enrolment", ErrScope, func(f *firstWorld) { f.asked.Worker, f.scope.Enrolment.Worker = "x", "x" }},
		{"another cell's enrolment", ErrScope, func(f *firstWorld) { f.asked.Cell, f.scope.Enrolment.Cell = "x", "x" }},
		{"an enrolment with no certificate", ErrScope, func(f *firstWorld) { f.asked.Certificate, f.scope.Enrolment.Certificate = "", "" }},

		{"storage not established as new", ErrNotFirst, func(f *firstWorld) { f.scope.Start.NewStorage = false }},
		{"VM files not established as absent", ErrNotFirst, func(f *firstWorld) { f.scope.Start.NoVMFiles = false }},
		{"no gate", ErrNotFirst, func(f *firstWorld) { f.scope.Start.Gated = false }},
		{"a store with no path", ErrNotFirst, func(f *firstWorld) { f.scope.Start.Store = FileStore{} }},
		{"another store than the worker's", ErrNotFirst, func(f *firstWorld) {
			f.scope.Start.Store = FileStore{Path: filepath.Join(f.d.t.TempDir(), "worker.json")}
		}},

		{"no link", ErrScope, func(f *firstWorld) { f.scope.Link = nil }},
		{"a link the worker never opened", ErrLinkClosed, func(f *firstWorld) {
			f.scope.Link = &Link{Team: dialA, Controller: f.scope.Controller, Epoch: 1}
		}},
		{"a link closed since", ErrLinkClosed, func(f *firstWorld) { f.d.w.CloseLink(f.scope.Link) }},
		{"a second link to the same controller", ErrNotFirst, func(f *firstWorld) { f.d.open(f.scope.Order) }},
		{"another team's link as well", ErrNotFirst, func(f *firstWorld) { f.d.open(f.d.assign(dialB, "b:1", 1, 1)) }},
		{"another team's order with no link", ErrNotFirst, func(f *firstWorld) { f.d.assign(dialB, "b:1", 1, 1) }},
		{"another controller than the link's", ErrScope, func(f *firstWorld) { f.scope.Controller = placementv1.ControllerName(host(dialB)) }},
		{"a team this machine does not serve", ErrNotServed, func(f *firstWorld) { f.scope.Order.Team = dialB }},
		{"another order number than the one held", ErrScope, func(f *firstWorld) { f.scope.Order.Seq = 2 }},
		{"another signed order than the one held", ErrScope, func(f *firstWorld) { f.scope.Order.Ref = Reference("another") }},
		{"a withdrawal in scope", ErrScope, func(f *firstWorld) { f.scope.Order.Withdrawn = true }},

		{"a team withdrawn since", ErrWithdrawn, func(f *firstWorld) { f.d.withdraw(dialA, 1, 2) }},
		{"an assignment replaced since", ErrScope, func(f *firstWorld) { f.d.assign(dialA, "a:2", 1, 2) }},
		{"an order at a higher epoch since", ErrLinkClosed, func(f *firstWorld) { f.d.assign(dialA, "a:1", 2, 2) }},
		{"a certificate at a higher epoch than the order", ErrStaleEpoch, func(f *firstWorld) {
			l, _, err := f.d.w.OpenLink(f.d.cert(dialA, 2), host(dialA), t0)
			if err != nil {
				f.d.t.Fatal(err)
			}
			f.scope.Link = l
		}},
		{"a team denied since", ErrLinkClosed, func(f *firstWorld) { f.d.deny(1, DenyList{Teams: []string{dialA}}) }},
		{"a team removed and assigned again", ErrNotFirst, func(f *firstWorld) {
			f.d.withdraw(dialA, 1, 2)
			f.d.remove(dialA, 1, 2)
			f.scope.Order = f.d.assign(dialA, "a:1", 1, 3)
			f.scope.Link = f.d.open(f.scope.Order)
		}},

		{"a sandbox held", ErrNotFirst, func(f *firstWorld) { f.d.resident(f.scope.Link) }},
		{"a sandbox ended", ErrNotFirst, func(f *firstWorld) {
			f.d.resident(f.scope.Link)
			if err := f.d.w.Destroy(f.scope.Link, "s", 1); err != nil {
				f.d.t.Fatal(err)
			}
		}},
		{"a sandbox ended and settled, with every list empty again", ErrNotFirst, func(f *firstWorld) {
			l := f.scope.Link
			f.d.resident(l)
			if err := errors.Join(f.d.w.Destroy(l, "s", 1), f.d.w.Settle(l, "s", 1)); err != nil {
				f.d.t.Fatal(err)
			}
			if list, err := f.d.w.List(l); err != nil || len(list) != 0 {
				f.d.t.Fatalf("the list after the end: %+v, %v", list, err)
			}
		}},

		// Each thing a worker stores of work or of another team refuses
		// by itself.
		{"a stored VM alone", ErrNotFirst, func(f *firstWorld) {
			f.hold(func(s *State) { s.VMs = append(s.VMs, VMRecord{Team: dialA, Session: "s", Generation: 1}) })
		}},
		{"an ended generation alone", ErrNotFirst, func(f *firstWorld) {
			f.hold(func(s *State) { s.Ended = append(s.Ended, VMRecord{Team: dialA, Session: "s", Generation: 1}) })
		}},
		{"an admitted generation alone", ErrNotFirst, func(f *firstWorld) {
			f.hold(func(s *State) { put(&s.Generations, dialA+"/s", 1) })
		}},
		{"a used grant alone", ErrNotFirst, func(f *firstWorld) {
			f.hold(func(s *State) { put(&s.Grants, dialA+"/grant00000000001", UsedGrant{}) })
		}},
		{"a lease alone", ErrNotFirst, func(f *firstWorld) {
			f.hold(func(s *State) { put(&s.Leases, dialA, HeldLease{Ref: Reference("lease")}) })
		}},
		{"a machine order alone", ErrNotFirst, func(f *firstWorld) {
			f.hold(func(s *State) { put(&s.Orders, "remove-"+dialB, [32]byte{}) })
		}},
		{"a removal alone", ErrNotFirst, func(f *firstWorld) {
			f.hold(func(s *State) { put(&s.Removed, dialB, "remove-"+dialB) })
		}},
		{"a withdrawn route alone", ErrNotFirst, func(f *firstWorld) {
			f.hold(func(s *State) { put(&s.Routes, dialB, WithdrawnRoute{Address: "b:1", Seq: 2}) })
		}},
		{"another team's epoch alone", ErrNotFirst, func(f *firstWorld) {
			f.hold(func(s *State) { put(&s.Epochs, dialB, 1) })
		}},
		{"another team's order reference alone", ErrNotFirst, func(f *firstWorld) {
			f.hold(func(s *State) { put(&s.ServeRefs, dialB, Reference("order")) })
		}},
		{"another team's limits alone", ErrNotFirst, func(f *firstWorld) {
			f.hold(func(s *State) { put(&s.Limits, dialB, limitsv1.Document{TeamID: dialB, Seq: 1}) })
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFirstWorld(t)
			c.change(f)
			f.refused(context.Background(), c.name, c.want)
		})
	}
}

// A worker whose store is no file has no start a file's path can stand
// for.
func TestFirstInventoryNeedsAFileStore(t *testing.T) {
	d := newDialer(t, &failingStore{})
	target := d.assign(dialA, "a:1", 1, 1)
	enrolment := inventoryv1.Enrolment{Operator: "o", Cell: "c", Worker: "w", Certificate: inventoryv1.CertificateDigest("machine certificate")}
	got, at, cursor, err := d.w.FirstInventory(context.Background(), enrolment, FirstInventoryScope{
		Enrolment:  enrolment,
		Order:      target,
		Controller: placementv1.ControllerName(host(dialA)),
		Link:       d.open(target),
		Start:      FirstStart{Store: FileStore{Path: filepath.Join(t.TempDir(), "worker.json")}, NewStorage: true, NoVMFiles: true, Gated: true},
	})
	if !errors.Is(err, ErrNotFirst) || !reflect.DeepEqual(got, inventoryv1.Snapshot{}) || !at.IsZero() || cursor != 0 {
		t.Errorf("snapshot %+v at %s, cursor %d, error %v, want %v", got, at, cursor, err, ErrNotFirst)
	}
}

// expiring is a context that is done from its second look on.
type expiring struct {
	context.Context
	looks int
}

func (e *expiring) Err() error {
	if e.looks++; e.looks > 1 {
		return context.DeadlineExceeded
	}
	return nil
}

func TestFirstInventoryNeedsItsContext(t *testing.T) {
	f := newFirstWorld(t)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	f.refused(cancelled, "a cancelled context", context.Canceled)
	late, done := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer done()
	f.refused(late, "a deadline already passed", context.DeadlineExceeded)
	f.refused(&expiring{Context: context.Background()}, "a deadline that passes during the capture", context.DeadlineExceeded)
}
