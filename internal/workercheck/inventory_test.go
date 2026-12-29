package workercheck

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const otherTeam = "tmnopqrstuvwx"

// inventoryWorld is a vectorWorld whose worker keeps the journal, at a
// clock the test moves.
type inventoryWorld struct {
	vectorWorld
	clock *time.Time
	// failing makes every Save fail while it is true.
	failing *bool
}

func newInventoryWorld(t *testing.T) inventoryWorld {
	clock := vectorLater.Add(time.Minute)
	return inventoryWorld{vectorWorld: newVectorWorld(t, "w1"), clock: &clock, failing: new(bool)}
}

type flakyStore struct {
	Store
	failing *bool
}

func (f flakyStore) Save(s State) error {
	if *f.failing {
		return errors.New("disk full")
	}
	return f.Store.Save(s)
}

// start is the worker as it starts on its journal, keeping the inventory
// journal or not.
func (v inventoryWorld) start(journal bool) *Worker {
	v.t.Helper()
	cfg := Config{
		Operator: "o", Cell: "c1", Worker: v.worker, Store: flakyStore{v.store, v.failing}, Enforcer: noMachine{}, StatementCreates: true,
		Identity:  func(time.Time) []ed25519.PublicKey { return public(seeded(3)) },
		Placement: func(time.Time) []ed25519.PublicKey { return public(seeded(1)) },
	}
	if journal {
		cfg.InventoryClock = func() time.Time { return *v.clock }
	}
	w, err := New(cfg)
	if err != nil {
		v.t.Fatal(err)
	}
	return w
}

// of is the same worker's world for another team.
func (v inventoryWorld) of(team string) inventoryWorld {
	v.team = team
	return v
}

// create makes generation of session under the team's serve order, with
// the statement numbered n, and returns the statement.
func (v inventoryWorld) create(w *Worker, l *Link, session string, generation int64, n int, now time.Time) string {
	v.t.Helper()
	r := vectorAsk(session, "standard")
	doc, _ := v.made(UnderOrder, 4, r, generation, n)
	if made, err := w.CreateUnderOrder(l, doc, r, now); err != nil || made.Repeat {
		v.t.Fatalf("create of %s generation %d: %+v, %v", session, generation, made, err)
	}
	return doc
}

func (v inventoryWorld) capture(w *Worker, after uint64) Inventory {
	v.t.Helper()
	c, err := w.CaptureInventory(after, *v.clock)
	if err != nil {
		v.t.Fatal(err)
	}
	return c
}

// underOrder is the identity of a generation created by statement n.
func underOrder(team, session string, generation int64, n int) inventoryv1.Identity {
	return inventoryv1.Identity{
		Team: team, Session: session, Generation: generation, Kind: "session", Class: "standard", Epoch: 7,
		Source: inventoryv1.Source{Under: UnderOrder, Seq: 4, CreateID: fmt.Sprintf("create%010d", n)},
	}
}

// posted signs c as the snapshot after applied and reads it back as the
// service does: the capture is one the protocol takes.
func posted(t *testing.T, c Inventory, applied inventoryv1.Applied) inventoryv1.Header {
	t.Helper()
	key := seeded(5)
	h, bodies, err := inventoryv1.SignSnapshot(key, inventoryv1.Header{
		Version: inventoryv1.Version, Op: inventoryv1.OpSnapshot,
		Enrolment: inventoryv1.Enrolment{Operator: "o", Cell: "c1", Worker: "w1", Certificate: inventoryv1.CertificateDigest("certificate")},
		Challenge: base64.RawURLEncoding.EncodeToString(make([]byte, inventoryv1.NonceBytes)),
		Applied:   applied, Seq: applied.Seq + 1, Cursor: c.Cursor, CapturedAt: c.CapturedAt,
	}, c.Snapshot)
	if err != nil {
		t.Fatalf("the capture does not sign: %v", err)
	}
	var parts []inventoryv1.Part
	for _, body := range bodies {
		var part inventoryv1.Part
		if part, err = body.Open(key.Public().(ed25519.PublicKey)); err != nil {
			t.Fatal(err)
		}
		parts = append(parts, part)
	}
	read, content, err := inventoryv1.Assemble(parts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = inventoryv1.DecodeSnapshot(read, content); err != nil {
		t.Fatalf("the service refuses the capture: %v", err)
	}
	return h
}

// wantApplied reads applied with no error, settled or not as want says.
func wantApplied(t *testing.T, what string, w *Worker, applied inventoryv1.Applied, want bool) {
	t.Helper()
	if settled, err := w.InventoryApplied(applied); settled != want || err != nil {
		t.Fatalf("%s: settled %v, %v", what, settled, err)
	}
}

func wantEvents(t *testing.T, what string, got, want []inventoryv1.Event) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s:\n got %+v\nwant %+v", what, got, want)
	}
}

// Two teams use one session id. A replay, a replacement, a confirmed end
// and a restart leave one event each of its exact team and generation,
// numbered on across the restart, and only the settlement of the exact
// snapshot sent forgets them.
func TestInventoryJournalsEachTeamsOwnGenerations(t *testing.T) {
	a := newInventoryWorld(t)
	b := a.of(otherTeam)
	w := a.start(true)
	a.serve(w)
	b.serve(w)
	la, lb := a.link(w), b.link(w)

	first := a.create(w, la, "s1", 1, 1, vectorNow)
	b.create(w, lb, "s1", 1, 2, vectorNow)
	if again, err := w.CreateUnderOrder(la, first, vectorAsk("s1", "standard"), vectorLater); err != nil || !again.Repeat {
		t.Fatalf("the repeat: %+v, %v", again, err)
	}
	a.create(w, la, "s1", 2, 3, vectorLater)
	if err := w.Destroy(lb, "s1", 1); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, "an end sent again", w.Destroy(lb, "s1", 1), ErrNoSuchSession)

	w = a.start(true)
	la = a.link(w)
	*a.clock = a.clock.Add(time.Minute)
	a.create(w, la, "s2", 1, 4, vectorLater)

	early, late, ended := signed.At(vectorNow), signed.At(vectorLater), signed.At(vectorLater.Add(time.Minute))
	want := []inventoryv1.Event{
		{N: 1, Type: inventoryv1.EventCreate, Identity: underOrder(vectorTeam, "s1", 1, 1), At: early},
		{N: 2, Type: inventoryv1.EventCreate, Identity: underOrder(otherTeam, "s1", 1, 2), At: early},
		{N: 3, Type: inventoryv1.EventEnd, Identity: underOrder(vectorTeam, "s1", 1, 1), At: late},
		{N: 4, Type: inventoryv1.EventCreate, Identity: underOrder(vectorTeam, "s1", 2, 3), At: late},
		{N: 5, Type: inventoryv1.EventEnd, Identity: underOrder(otherTeam, "s1", 1, 2), At: ended},
		{N: 6, Type: inventoryv1.EventCreate, Identity: underOrder(vectorTeam, "s2", 1, 4), At: late},
	}
	c := a.capture(w, 0)
	wantEvents(t, "the events after a restart", c.Snapshot.Events, want)
	host := la.Controller
	wantLinks := []inventoryv1.Link{
		{Team: vectorTeam, Controller: host, Epoch: 7, State: inventoryv1.LinkUp},
		{Team: otherTeam, Controller: host, Epoch: 7, State: inventoryv1.LinkDown},
	}
	wantHoldings := []inventoryv1.Holding{
		{Identity: underOrder(vectorTeam, "s1", 2, 3), CreatedAt: late},
		{Identity: underOrder(vectorTeam, "s2", 1, 4), CreatedAt: late},
	}
	if c.Cursor != 6 || !slices.Equal(c.Snapshot.Links, wantLinks) || !slices.Equal(c.Snapshot.Holdings, wantHoldings) || len(c.Snapshot.Leases) != 0 {
		t.Fatalf("the capture: %+v", c)
	}
	h := posted(t, c, inventoryv1.Applied{})

	// The capture is the caller's: nothing it does to it reaches the journal.
	c.Snapshot.Events[0].Team, c.Snapshot.Holdings[0].Team = "changed", "changed"
	wantEvents(t, "the events after the caller changed its copy", a.capture(w, 0).Snapshot.Events, want)

	_, err := w.InventoryApplied(h.Settled())
	wantRefusal(t, "a settlement of a snapshot never stored as sent", err, ErrInventory)
	if err = w.InventorySending(h); err != nil {
		t.Fatal(err)
	}
	a.create(w, la, "s3", 1, 5, vectorLater)
	want = append(want, inventoryv1.Event{N: 7, Type: inventoryv1.EventCreate, Identity: underOrder(vectorTeam, "s3", 1, 5), At: late})

	w.CloseLink(la)
	w = a.start(true)
	a.link(w)
	wantApplied(t, "the service still holds what the snapshot followed", w, h.Applied, false)
	_, err = w.InventoryApplied(inventoryv1.Applied{Seq: 3, Digest: h.Digest(), Cursor: 6})
	wantRefusal(t, "another snapshot applied", err, inventoryv1.ErrDiverged)
	wantEvents(t, "the events after answers that settle nothing", a.capture(w, 0).Snapshot.Events, want)

	wantApplied(t, "the settlement of the snapshot sent", w, h.Settled(), true)
	w = a.start(true)
	la = a.link(w)
	_, err = w.CaptureInventory(0, *a.clock)
	wantRefusal(t, "a capture from before the events forgotten", err, ErrInventory)
	_, err = w.CaptureInventory(8, *a.clock)
	wantRefusal(t, "a capture from past the last event", err, ErrInventory)
	c = a.capture(w, 6)
	wantEvents(t, "the events the snapshot did not carry", c.Snapshot.Events, want[6:])
	posted(t, c, h.Settled())

	// Usage still has the ended generation: Settle alone forgets it.
	if _, err = w.Admitted(la, "s1", 1); err != nil {
		t.Fatalf("the ended generation after the inventory settled: %v", err)
	}
	if err = w.Settle(la, "s1", 1); err != nil {
		t.Fatal(err)
	}
	wantEvents(t, "the events after usage settled", a.capture(w, 6).Snapshot.Events, want[6:])
}

// An event is stored in the Save that stores its record, and forgotten in
// the Save that stores its settlement: a Save that fails does neither.
func TestInventoryEventIsStoredWithItsRecord(t *testing.T) {
	v := newInventoryWorld(t)
	w := v.start(true)
	v.serve(w)
	l := v.link(w)
	r := vectorAsk("s1", "standard")
	doc, _ := v.made(UnderOrder, 4, r, 1, 1)

	*v.failing = true
	if _, err := w.CreateUnderOrder(l, doc, r, vectorNow); err == nil {
		t.Fatal("a create went on without its journal entry")
	}
	*v.failing = false
	if c := v.capture(w, 0); c.Cursor != 0 || len(c.Snapshot.Holdings) != 0 || len(c.Snapshot.Events) != 0 {
		t.Fatalf("the refused create left evidence: %+v", c)
	}
	if _, err := w.CreateUnderOrder(l, doc, r, vectorNow); err != nil {
		t.Fatal(err)
	}

	*v.failing = true
	if err := w.Destroy(l, "s1", 1); err == nil {
		t.Fatal("an end went on without its journal entry")
	}
	*v.failing = false
	created := inventoryv1.Event{N: 1, Type: inventoryv1.EventCreate, Identity: underOrder(vectorTeam, "s1", 1, 1), At: signed.At(vectorNow)}
	c := v.capture(w, 0)
	wantEvents(t, "the events after an end that was not stored", c.Snapshot.Events, []inventoryv1.Event{created})
	if len(c.Snapshot.Holdings) != 1 {
		t.Fatalf("the generation is still held: %+v", c.Snapshot.Holdings)
	}
	if err := w.Destroy(l, "s1", 1); err != nil {
		t.Fatal(err)
	}
	want := []inventoryv1.Event{created, {N: 2, Type: inventoryv1.EventEnd, Identity: created.Identity, At: signed.At(*v.clock)}}
	c = v.capture(w, 0)
	h := posted(t, c, inventoryv1.Applied{})

	*v.failing = true
	if err := w.InventorySending(h); err == nil {
		t.Fatal("a header was taken as stored")
	}
	*v.failing = false
	_, err := w.InventoryApplied(h.Settled())
	wantRefusal(t, "a settlement of a header that was not stored", err, ErrInventory)
	if err = w.InventorySending(h); err != nil {
		t.Fatal(err)
	}
	*v.failing = true
	if settled, failed := w.InventoryApplied(h.Settled()); settled || failed == nil {
		t.Fatalf("events were forgotten without the write: %v, %v", settled, failed)
	}
	*v.failing = false
	w = v.start(true)
	wantEvents(t, "the events after a settlement that was not stored", v.capture(w, 0).Snapshot.Events, want)
	wantApplied(t, "the settlement once the write works", w, h.Settled(), true)
	if c = v.capture(w, 2); c.Cursor != 2 || len(c.Snapshot.Events) != 0 {
		t.Fatalf("the capture after the settlement: %+v", c)
	}
}

// A worker that never kept the journal stores nothing of it. One that
// keeps it refuses to answer for a VM it held before, and once a record
// has no exact identity or an event went by unjournaled.
func TestInventoryRefusesIncompleteEvidence(t *testing.T) {
	v := newInventoryWorld(t)
	w := v.start(false)
	v.serve(w)
	l := v.link(w)
	v.create(w, l, "s1", 1, 1, vectorNow)
	_, err := w.CaptureInventory(0, *v.clock)
	wantRefusal(t, "a capture where no journal is kept", err, ErrNoInventory)
	wantRefusal(t, "a header where no journal is kept", w.InventorySending(inventoryv1.Header{}), ErrNoInventory)
	s, err := v.store.Load()
	if err != nil || s.Inventory != nil {
		t.Fatalf("a worker with the journal off stored one: %+v, %v", s.Inventory, err)
	}

	w = v.start(true)
	v.link(w)
	_, err = w.CaptureInventory(0, *v.clock)
	wantRefusal(t, "a capture of what was held before the journal", err, ErrInventory)

	// A record from before admissions were stored has no exact identity.
	v = newInventoryWorld(t)
	w = v.start(true)
	v.serve(w)
	l = v.link(w)
	v.create(w, l, "s1", 1, 1, vectorNow)
	held := inventoryv1.Holding{Identity: underOrder(vectorTeam, "s1", 1, 1), CreatedAt: signed.At(vectorNow)}
	if c := v.capture(w, 0); c.Cursor != 1 || !slices.Equal(c.Snapshot.Holdings, []inventoryv1.Holding{held}) {
		t.Fatalf("the capture of a journaled holding: %+v", c)
	}
	_, err = w.CaptureInventory(0, vectorNow.Add(-time.Minute))
	wantRefusal(t, "a capture before the holding was created", err, ErrInventory)
	if s, err = v.store.Load(); err != nil {
		t.Fatal(err)
	}
	s.VMs[0].Admission = Admission{}
	if err = v.store.Save(s); err != nil {
		t.Fatal(err)
	}
	w = v.start(true)
	l = v.link(w)
	_, err = w.CaptureInventory(0, *v.clock)
	wantRefusal(t, "a capture of a record with no admission", err, ErrNoReference)
	if err = w.Destroy(l, "s1", 1); err != nil {
		t.Fatalf("the end of a record with no admission: %v", err)
	}
	w = v.start(true)
	_, err = w.CaptureInventory(0, *v.clock)
	wantRefusal(t, "a capture after an end that could not be named", err, ErrInventory)

	// A journal that was off while something ended says so afterwards.
	v = newInventoryWorld(t)
	w = v.start(true)
	v.serve(w)
	l = v.link(w)
	v.create(w, l, "s1", 1, 1, vectorNow)
	w = v.start(false)
	l = v.link(w)
	if err = w.Destroy(l, "s1", 1); err != nil {
		t.Fatal(err)
	}
	w = v.start(true)
	_, err = w.CaptureInventory(0, *v.clock)
	wantRefusal(t, "a capture after the journal was off for an end", err, ErrInventory)
}

// A journal answers only for a machine it has watched from its first VM.
// One begun after a VM was admitted, even a VM since ended and settled,
// gives no inventory on the first capture, after the first link, after
// later creates and ends, and after a restart, and holds back nothing
// else. One begun on a machine with nothing stored answers from event 1.
func TestInventoryJournalBeginsBeforeTheFirstVM(t *testing.T) {
	refused := func(v inventoryWorld, w *Worker, what string) {
		t.Helper()
		_, err := w.CaptureInventory(0, *v.clock)
		wantRefusal(t, "a capture "+what, err, ErrInventory)
		wantRefusal(t, "a header "+what, w.InventorySending(inventoryv1.Header{Op: inventoryv1.OpSnapshot}), ErrInventory)
		_, err = w.InventoryApplied(inventoryv1.Applied{})
		wantRefusal(t, "a settlement "+what, err, ErrInventory)
	}

	// Created, ended and settled with the journal off: no record is left.
	v := newInventoryWorld(t)
	w := v.start(false)
	v.serve(w)
	l := v.link(w)
	v.create(w, l, "s1", 1, 1, vectorNow)
	if err := w.Destroy(l, "s1", 1); err != nil {
		t.Fatal(err)
	}
	if err := w.Settle(l, "s1", 1); err != nil {
		t.Fatal(err)
	}
	s, err := v.store.Load()
	if err != nil || len(s.VMs)+len(s.Ended) != 0 || s.Inventory != nil {
		t.Fatalf("the state after a settled end with the journal off: %+v, %v", s, err)
	}

	w = v.start(true)
	refused(v, w, "before anything is stored")
	if s, err = v.store.Load(); err != nil || s.Inventory != nil {
		t.Fatalf("a refused capture stored a journal: %+v, %v", s.Inventory, err)
	}
	l = v.link(w)
	refused(v, w, "after the first link")

	// What the machine does for its teams goes on as before.
	v.create(w, l, "s2", 1, 2, vectorLater)
	v.create(w, l, "s2", 2, 3, vectorLater)
	if _, err = w.Admitted(l, "s2", 1); err != nil {
		t.Fatalf("the replaced generation: %v", err)
	}
	if err = w.Settle(l, "s2", 1); err != nil {
		t.Fatal(err)
	}
	if err = w.Destroy(l, "s2", 2); err != nil {
		t.Fatal(err)
	}
	if err = w.Settle(l, "s2", 2); err != nil {
		t.Fatal(err)
	}
	refused(v, w, "after later creates and ends")

	w = v.start(true)
	refused(v, w, "after a restart")
	v.link(w)
	refused(v, w, "after a restart and a link")
	if s, err = v.store.Load(); err != nil || s.Inventory == nil || s.Inventory.Gap == "" {
		t.Fatalf("the stored journal does not say it began late: %+v, %v", s.Inventory, err)
	}

	// A generation still held from before the journal is not reported as
	// a holding with no create.
	v = newInventoryWorld(t)
	w = v.start(false)
	v.serve(w)
	v.create(w, v.link(w), "s1", 1, 1, vectorNow)
	w = v.start(true)
	refused(v, w, "of a holding from before the journal")
	l = v.link(w)
	if err = w.Destroy(l, "s1", 1); err != nil {
		t.Fatal(err)
	}
	refused(v, w, "after the end of a holding from before the journal")

	// A journal that stored nothing before it was turned off began nothing.
	v = newInventoryWorld(t)
	w = v.start(true)
	if c := v.capture(w, 0); c.Cursor != 0 || len(c.Snapshot.Holdings)+len(c.Snapshot.Events) != 0 {
		t.Fatalf("the capture of a machine that did nothing: %+v", c)
	}
	w = v.start(false)
	v.serve(w)
	v.create(w, v.link(w), "s1", 1, 1, vectorNow)
	w = v.start(true)
	refused(v, w, "after a create between two starts of the journal")

	// A machine that keeps the journal from an empty store begins at event 1.
	v = newInventoryWorld(t)
	w = v.start(true)
	v.serve(w)
	l = v.link(w)
	v.create(w, l, "s1", 1, 1, vectorNow)
	c := v.capture(w, 0)
	created := inventoryv1.Event{N: 1, Type: inventoryv1.EventCreate, Identity: underOrder(vectorTeam, "s1", 1, 1), At: signed.At(vectorNow)}
	wantEvents(t, "the first create of a journal begun in time", c.Snapshot.Events, []inventoryv1.Event{created})
	if c.Cursor != 1 || len(c.Snapshot.Holdings) != 1 {
		t.Fatalf("the capture of a journal begun in time: %+v", c)
	}
	posted(t, c, inventoryv1.Applied{})
}

// A journal answers for a team's links only on a machine it has watched
// from that team's assignment. One begun after a team was assigned, with
// a link checked since or none, gives no inventory before or after the
// next link or a restart. One kept from an empty store lists no link for
// an assigned team until one is checked, across a restart, then the link
// and the first create.
func TestInventoryJournalBeginsBeforeTheFirstAssignment(t *testing.T) {
	for name, linked := range map[string]bool{"a link checked": true, "assigned only": false} {
		t.Run(name, func(t *testing.T) {
			v := newInventoryWorld(t)
			w := v.start(false)
			v.serve(w)
			if linked {
				v.link(w)
			}
			s, err := v.store.Load()
			if err != nil || len(s.VMs)+len(s.Ended)+len(s.Generations)+len(s.Grants)+len(s.Leases) != 0 || s.Inventory != nil {
				t.Fatalf("the state with the journal never kept: %+v, %v", s, err)
			}

			w = v.start(true)
			_, err = w.CaptureInventory(0, *v.clock)
			wantRefusal(t, "a capture before any link is checked again", err, ErrInventory)
			wantRefusal(t, "a header before any link is checked again", w.InventorySending(inventoryv1.Header{Op: inventoryv1.OpSnapshot}), ErrInventory)
			if s, err = v.store.Load(); err != nil || s.Inventory != nil {
				t.Fatalf("a refused capture stored a journal: %+v, %v", s.Inventory, err)
			}
			l := v.link(w)
			_, err = w.CaptureInventory(0, *v.clock)
			wantRefusal(t, "a capture after the next link", err, ErrInventory)
			v.create(w, l, "s1", 1, 1, vectorNow)

			w = v.start(true)
			_, err = w.CaptureInventory(0, *v.clock)
			wantRefusal(t, "a capture after a restart", err, ErrInventory)
			if s, err = v.store.Load(); err != nil || s.Inventory == nil || s.Inventory.Gap == "" {
				t.Fatalf("the stored journal does not say it began late: %+v, %v", s.Inventory, err)
			}
		})
	}

	v := newInventoryWorld(t)
	w := v.start(true)
	empty := func(what string) {
		t.Helper()
		if c := v.capture(w, 0); c.Cursor != 0 || len(c.Snapshot.Links)+len(c.Snapshot.Holdings)+len(c.Snapshot.Events) != 0 {
			t.Fatalf("the capture %s: %+v", what, c)
		}
	}
	empty("of an empty store")
	v.serve(w)
	empty("of a team assigned and never linked")
	w = v.start(true)
	empty("of a team assigned and never linked, after a restart")
	l := v.link(w)
	v.create(w, l, "s1", 1, 1, vectorNow)
	c := v.capture(w, 0)
	created := inventoryv1.Event{N: 1, Type: inventoryv1.EventCreate, Identity: underOrder(vectorTeam, "s1", 1, 1), At: signed.At(vectorNow)}
	wantEvents(t, "the first create of a journal kept from the assignment", c.Snapshot.Events, []inventoryv1.Event{created})
	up := []inventoryv1.Link{{Team: vectorTeam, Controller: l.Controller, Epoch: 7, State: inventoryv1.LinkUp}}
	if c.Cursor != 1 || len(c.Snapshot.Holdings) != 1 || !slices.Equal(c.Snapshot.Links, up) {
		t.Fatalf("the capture of a journal kept from the assignment: %+v", c)
	}
	posted(t, c, inventoryv1.Applied{})
}

// A create under a lease is named by the lease's seq and its statement,
// and the lease is listed as taken.
func TestInventoryNamesTheLeaseTaken(t *testing.T) {
	vecs := vectors(t)
	v := newInventoryWorld(t)
	w := v.start(true)
	v.serve(w)
	l := v.link(w)
	if _, err := w.CreateUnderLease(l, vecs["lease"].Envelope, vecs["statement_under_lease"].Envelope, vectorAsk("s1", "standard"), vectorNow); err != nil {
		t.Fatal(err)
	}
	record, err := w.VM(l, "s1")
	if err != nil {
		t.Fatal(err)
	}
	w.CloseLink(l)
	c := v.capture(w, 0)
	want := inventoryv1.Identity{
		Team: vectorTeam, Session: "s1", Generation: record.Generation, Kind: "session", Class: "standard", Epoch: 7,
		Source: inventoryv1.Source{Under: UnderLease, Seq: 12, CreateID: vectorCreate},
	}
	wantEvents(t, "the lease create", c.Snapshot.Events, []inventoryv1.Event{{N: 1, Type: inventoryv1.EventCreate, Identity: want, At: signed.At(vectorNow)}})
	if !slices.Equal(c.Snapshot.Leases, []inventoryv1.LeaseSeen{{Team: vectorTeam, Epoch: 7, Class: "standard", Seq: 12}}) {
		t.Fatalf("the leases taken: %+v", c.Snapshot.Leases)
	}
	if len(c.Snapshot.Links) != 1 || c.Snapshot.Links[0].State != inventoryv1.LinkDown {
		t.Fatalf("the closed link: %+v", c.Snapshot.Links)
	}
	posted(t, c, inventoryv1.Applied{})
}

// certificate is a team certificate of the controller that holds host, at
// epoch, and the key it is presented with.
func (v inventoryWorld) certificate(host ed25519.PrivateKey, epoch int64) (string, ed25519.PublicKey) {
	key := host.Public().(ed25519.PublicKey)
	return checktest.Sign(seeded(3), signed.TeamCertificate, TeamCertificate{
		Version: 1, Operator: "o", CellID: "c1", TeamID: v.team, Epoch: epoch, PublicKey: placementv1.ControllerName(key),
		IssuedAt: signed.At(vectorNow.Add(-time.Minute)), NotAfter: signed.At(vectorNow.Add(time.Hour)),
	}), key
}

// A team is listed with the controller and epoch of the last link checked
// for it, stored before that link opens, and is up only while that very
// link is live: a restart, a close and a link to another controller are
// never reported as it.
func TestInventoryLinkIsUpOnlyWhileItIsLive(t *testing.T) {
	v := newInventoryWorld(t)
	w := v.start(true)
	v.serve(w)
	host, other := seeded(2), seeded(4)
	entry := func(key ed25519.PrivateKey, epoch int64, state string) inventoryv1.Link {
		return inventoryv1.Link{Team: vectorTeam, Controller: placementv1.ControllerName(key.Public().(ed25519.PublicKey)), Epoch: epoch, State: state}
	}
	links := func(what string, want ...inventoryv1.Link) {
		t.Helper()
		if got := v.capture(w, 0).Snapshot.Links; !slices.Equal(got, want) {
			t.Fatalf("%s: links %+v, want %+v", what, got, want)
		}
	}
	link := func(host ed25519.PrivateKey, epoch int64) (*Link, error) {
		cert, key := v.certificate(host, epoch)
		l, _, err := w.OpenLink(cert, key, vectorNow)
		return l, err
	}
	links("a team that never linked")

	*v.failing = true
	if _, err := link(host, 7); err == nil {
		t.Fatal("a link opened before the journal held it")
	}
	*v.failing = false
	links("a link that was not stored")
	l, err := link(host, 7)
	if err != nil {
		t.Fatal(err)
	}
	links("the live link", entry(host, 7, inventoryv1.LinkUp))
	w.CloseLink(l)
	links("the closed link", entry(host, 7, inventoryv1.LinkDown))

	w = v.start(true)
	links("the link before a restart", entry(host, 7, inventoryv1.LinkDown))
	target := w.DialTargets()[0]
	cert, key := v.certificate(other, 7)
	*v.failing = true
	if _, _, err = w.OpenLinkFor(target, cert, key, vectorNow); err == nil {
		t.Fatal("a dialed link opened before the journal held it")
	}
	*v.failing = false
	links("a dialed link that was not stored", entry(host, 7, inventoryv1.LinkDown))
	cert, key = v.certificate(host, 7)
	if l, _, err = w.OpenLinkFor(target, cert, key, vectorNow); err != nil {
		t.Fatal(err)
	}
	links("the dialed link", entry(host, 7, inventoryv1.LinkUp))

	second, err := link(other, 7)
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.CaptureInventory(0, *v.clock)
	wantRefusal(t, "live links to two controllers", err, ErrInventory)
	w.CloseLink(second)
	_, err = w.CaptureInventory(0, *v.clock)
	wantRefusal(t, "a live link that is not the last one checked", err, ErrInventory)
	w.CloseLink(l)
	links("the last link checked, closed", entry(other, 7, inventoryv1.LinkDown))

	*v.failing = true
	if _, err = link(other, 8); err == nil {
		t.Fatal("an epoch was raised without its write")
	}
	*v.failing = false
	links("an epoch that was not stored", entry(other, 7, inventoryv1.LinkDown))
	if _, err = link(other, 8); err != nil {
		t.Fatal(err)
	}
	links("the link at the next epoch", entry(other, 8, inventoryv1.LinkUp))

	withdrawal := checktest.Sign(seeded(3), signed.ServeOrder, ServeOrder{
		Version: 1, Operator: "o", CellID: "c1", WorkerID: "w1", TeamID: vectorTeam, Epoch: 8,
		Action: ActionWithdraw, Seq: 5, IssuedAt: signed.At(vectorNow.Add(-10 * time.Second)),
	})
	if err = v.apply(w, withdrawal); err != nil {
		t.Fatal(err)
	}
	removal := checktest.Sign(seeded(1), signed.MachineOrder, RemoveTeamOrder{
		Version: 1, Operator: "o", CellID: "c1", WorkerID: "w1", OrderID: "remove-1", Action: ActionRemoveTeam, TeamID: vectorTeam, Epoch: 8,
		WithdrawalSeq: 5, IssuedAt: signed.At(vectorNow.Add(-10 * time.Second)), NotAfter: signed.At(vectorNow.Add(time.Hour)),
	})
	if err = w.RemoveTeam(context.Background(), "o", "c1", string(signed.MachineOrder), removal, public(seeded(1)), vectorNow); err != nil {
		t.Fatal(err)
	}
	links("a removed team")
}

// A journal that is kept takes a team's last link also while it is turned
// off, on both ways a link opens and in the write that opens it: turned on
// again with no link live, it reports that controller and epoch down, not a
// team that never linked nor the controller checked before.
func TestInventoryKeepsALinkCheckedWhileTheJournalIsOff(t *testing.T) {
	host, other, third := seeded(2), seeded(4), seeded(6)
	for name, open := range map[string]func(v inventoryWorld, w *Worker, ctl ed25519.PrivateKey) (*Link, error){
		"answered": func(v inventoryWorld, w *Worker, ctl ed25519.PrivateKey) (*Link, error) {
			cert, key := v.certificate(ctl, 7)
			l, _, err := w.OpenLink(cert, key, vectorNow)
			return l, err
		},
		"dialed": func(v inventoryWorld, w *Worker, ctl ed25519.PrivateKey) (*Link, error) {
			cert, key := v.certificate(ctl, 7)
			l, _, err := w.OpenLinkFor(w.DialTargets()[0], cert, key, vectorNow)
			return l, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			v := newInventoryWorld(t)
			w := v.start(true)
			v.serve(w)
			entry := func(ctl ed25519.PrivateKey, epoch int64, state string) inventoryv1.Link {
				return inventoryv1.Link{Team: vectorTeam, Controller: placementv1.ControllerName(ctl.Public().(ed25519.PublicKey)), Epoch: epoch, State: state}
			}
			links := func(what string, want ...inventoryv1.Link) {
				t.Helper()
				if got := v.capture(w, 0).Snapshot.Links; !slices.Equal(got, want) {
					t.Fatalf("%s: links %+v, want %+v", what, got, want)
				}
			}
			links("a team that never linked")

			w = v.start(false)
			_, err := open(v, w, host)
			if err != nil {
				t.Fatal(err)
			}
			w = v.start(true)
			links("the team's first link, checked while the journal was off", entry(host, 7, inventoryv1.LinkDown))

			w = v.start(false)
			if _, err = open(v, w, other); err != nil {
				t.Fatal(err)
			}
			w = v.start(true)
			links("another controller's link, checked while the journal was off", entry(other, 7, inventoryv1.LinkDown))

			w = v.start(false)
			*v.failing = true
			if _, err = open(v, w, third); err == nil {
				t.Fatal("a link opened while the journal was off and did not hold it")
			}
			*v.failing = false
			w = v.start(true)
			links("a link that was not stored while the journal was off", entry(other, 7, inventoryv1.LinkDown))
			l, err := open(v, w, other)
			if err != nil {
				t.Fatal(err)
			}
			links("the last link checked, live again", entry(other, 7, inventoryv1.LinkUp))
			w.CloseLink(l)

			w = v.start(false)
			cert, key := v.certificate(other, 8)
			if _, _, err = w.OpenLink(cert, key, vectorNow); err != nil {
				t.Fatal(err)
			}
			w = v.start(true)
			links("a link at the next epoch, checked while the journal was off", entry(other, 8, inventoryv1.LinkDown))
		})
	}

	// A machine that never kept the journal writes nothing for a link.
	v := newInventoryWorld(t)
	w := v.start(false)
	v.serve(w)
	*v.failing = true
	v.link(w)
	cert, key := v.certificate(seeded(4), 7)
	if _, _, err := w.OpenLinkFor(w.DialTargets()[0], cert, key, vectorNow); err != nil {
		t.Fatal(err)
	}
	*v.failing = false
	if s, err := v.store.Load(); err != nil || s.Inventory != nil {
		t.Fatalf("a machine that never kept the journal stored one: %+v, %v", s.Inventory, err)
	}
}

// leaseAt is a lease of the team at epoch that lets this machine hold
// one resident of class.
func (v inventoryWorld) leaseAt(epoch int64, class string, seq int64) string {
	v.t.Helper()
	doc, err := placementv1.SignLease(seeded(1), placementv1.Lease{
		Version: 1, Cell: "c1", Team: v.team, Epoch: epoch, Class: class, Seq: seq,
		Workers:  []placementv1.LeaseWorker{{Worker: "w1", Residents: 1}, {Worker: "w2", Residents: 1}},
		IssuedAt: signed.At(vectorNow.Add(-10 * time.Second)), NotAfter: signed.At(vectorNow.Add(time.Hour)),
	})
	if err != nil {
		v.t.Fatal(err)
	}
	return doc
}

// underLease asks on l for generation 1 of session under lease, whose seq
// is seq, with the statement numbered n.
func (v inventoryWorld) underLease(w *Worker, l *Link, lease string, seq int64, session, class string, n int) error {
	v.t.Helper()
	r := vectorAsk(session, class)
	made, err := placementv1.SignStatement(seeded(2), placementv1.Statement{
		Version: 1, Cell: "c1", Worker: v.worker, Team: v.team, Epoch: l.Epoch, Under: UnderLease, Seq: seq,
		Session: r.Session, Kind: r.Kind, Class: r.Class, Generation: 1, Shape: r.Shape, EndBy: signed.At(r.EndsAt),
		CreateID: fmt.Sprintf("create%010d", n), IssuedAt: signed.At(vectorNow.Add(-10 * time.Second)), CreateBy: signed.At(vectorNow.Add(50 * time.Second)),
	})
	if err != nil {
		v.t.Fatal(err)
	}
	_, err = w.CreateUnderLease(l, lease, made, r, vectorNow)
	return err
}

// The journal keeps the highest lease taken for each team at each epoch,
// written with the lease also when its create is then refused: a lease of
// a later epoch, a restart and a time turned off leave the earlier epoch's
// row, and a refused create leaves no event.
func TestInventoryKeepsTheLeaseOfEachEpoch(t *testing.T) {
	v := newInventoryWorld(t)
	o := v.of(otherTeam)
	w := v.start(true)
	v.serve(w)
	o.serve(w)
	l := v.link(w)
	seen := func(team string, epoch int64, class string, seq int64) inventoryv1.LeaseSeen {
		return inventoryv1.LeaseSeen{Team: team, Epoch: epoch, Class: class, Seq: seq}
	}
	leases := func(what string, events uint64, want ...inventoryv1.LeaseSeen) Inventory {
		t.Helper()
		c := v.capture(w, 0)
		if !slices.Equal(c.Snapshot.Leases, want) || c.Cursor != events || uint64(len(c.Snapshot.Events)) != events {
			t.Fatalf("%s: leases %+v and %d events, want %+v and %d", what, c.Snapshot.Leases, c.Cursor, want, events)
		}
		return c
	}

	err := v.underLease(w, l, v.leaseAt(7, "standard", 12), 12, "s1", "standard", 1)
	if err != nil {
		t.Fatal(err)
	}
	err = v.underLease(w, l, v.leaseAt(7, "standard", 13), 13, "s2", "standard", 2)
	wantRefusal(t, "a second resident under a higher lease that lets one", err, ErrLeaseFull)
	early := leases("a higher lease whose create was refused", 1, seen(vectorTeam, 7, "standard", 13))
	if err = o.underLease(w, o.link(w), o.leaseAt(7, "standard", 2), 2, "s1", "standard", 3); err != nil {
		t.Fatal(err)
	}

	cert, key := v.certificate(seeded(2), 8)
	l, _, err = w.OpenLink(cert, key, vectorNow)
	if err != nil {
		t.Fatal(err)
	}
	next := v.leaseAt(8, "large", 3)
	*v.failing = true
	if err = v.underLease(w, l, next, 3, "b1", "large", 4); err == nil {
		t.Fatal("a lease was taken without its write")
	}
	*v.failing = false
	leases("a lease that was not stored", 2, seen(vectorTeam, 7, "standard", 13), seen(otherTeam, 7, "standard", 2))
	if err = v.underLease(w, l, next, 3, "b1", "large", 4); err != nil {
		t.Fatal(err)
	}
	c := leases("a lease at the next epoch", 3, seen(vectorTeam, 7, "standard", 13), seen(vectorTeam, 8, "large", 3), seen(otherTeam, 7, "standard", 2))

	// A capture is the caller's: no later lease and nothing done to it
	// reaches another.
	c.Snapshot.Leases[0].Seq = 99
	err = v.underLease(w, l, v.leaseAt(8, "large", 4), 4, "b2", "large", 5)
	wantRefusal(t, "a second resident under a higher lease at the next epoch", err, ErrLeaseFull)
	want := []inventoryv1.LeaseSeen{seen(vectorTeam, 7, "standard", 13), seen(vectorTeam, 8, "large", 4), seen(otherTeam, 7, "standard", 2)}
	leases("a higher lease at the next epoch whose create was refused", 3, want...)
	if got := early.Snapshot.Leases; !slices.Equal(got, []inventoryv1.LeaseSeen{seen(vectorTeam, 7, "standard", 13)}) {
		t.Fatalf("an earlier capture after later leases: %+v", got)
	}

	w = v.start(true)
	posted(t, leases("both epochs after a restart", 3, want...), inventoryv1.Applied{})

	w = v.start(false)
	if l, _, err = w.OpenLink(cert, key, vectorNow); err != nil {
		t.Fatal(err)
	}
	err = v.underLease(w, l, v.leaseAt(8, "large", 5), 5, "b2", "large", 6)
	wantRefusal(t, "a second resident under a lease taken while the journal was off", err, ErrLeaseFull)
	w = v.start(true)
	want[1].Seq = 5
	posted(t, leases("a lease taken while the journal was off", 3, want...), inventoryv1.Applied{})

	// A lease taken before the journal was kept is in none, and nothing is
	// made up for the epochs before it.
	v = newInventoryWorld(t)
	w = v.start(false)
	v.serve(w)
	l = v.link(w)
	withdrawal := checktest.Sign(seeded(3), signed.ServeOrder, ServeOrder{
		Version: 1, Operator: "o", CellID: "c1", WorkerID: "w1", TeamID: vectorTeam, Epoch: 7,
		Action: ActionWithdraw, Seq: 5, IssuedAt: signed.At(vectorNow.Add(-10 * time.Second)),
	})
	if err = v.apply(w, withdrawal); err != nil {
		t.Fatal(err)
	}
	err = v.underLease(w, l, v.leaseAt(7, "standard", 12), 12, "s1", "standard", 1)
	wantRefusal(t, "a create of a withdrawn team under a lease", err, ErrWithdrawn)
	s, err := v.store.Load()
	if err != nil || len(s.Leases) != 1 || len(s.VMs)+len(s.Generations)+len(s.Grants) != 0 || s.Inventory != nil {
		t.Fatalf("the state after a lease taken with the journal never kept: %+v, %v", s, err)
	}
	w = v.start(true)
	_, err = w.CaptureInventory(0, *v.clock)
	wantRefusal(t, "a capture after a lease from before the journal", err, ErrInventory)
}
