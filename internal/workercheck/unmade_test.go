package workercheck

import (
	"fmt"
	"slices"
	"testing"

	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
)

// The mark that the machine refused a create before it made a VM is
// written only on the record that stands for exactly that create, on its
// own controller's link. It stays with the record when the generation is
// retired and after a restart, and the generation and its statement stay
// used.
func TestOnlyTheStandingCreateIsWrittenDownAsUnmade(t *testing.T) {
	a := newVectorWorld(t, "w1")
	b := a
	b.team = "tmnopqrstuvwx"
	w := a.open()
	a.serve(w)
	b.serve(w)
	la, lb := a.link(w), b.link(w)
	r := vectorAsk("s1", "standard")
	doc, id := a.made(UnderOrder, 4, r, 3, 1)
	if _, err := w.CreateUnderOrder(la, doc, r, vectorNow); err != nil {
		t.Fatal(err)
	}

	wantRefusal(t, "another team's link", w.Unmade(lb, "s1", 3, id), ErrNoSuchSession)
	wantRefusal(t, "a session with no record", w.Unmade(la, "s2", 3, id), ErrNoSuchSession)
	wantRefusal(t, "another generation", w.Unmade(la, "s1", 2, id), ErrGeneration)
	wantRefusal(t, "another create", w.Unmade(la, "s1", 3, "create0000000009"), ErrGeneration)
	if rec, err := w.VM(la, "s1"); err != nil || rec.Unmade {
		t.Fatalf("after the refused marks the record is %+v, %v", rec, err)
	}
	_, err := w.Ended(la, "s1", 3)
	wantRefusal(t, "a generation that stands, asked as ended", err, ErrNoSuchSession)

	for range 2 {
		if err = w.Unmade(la, "s1", 3, id); err != nil {
			t.Fatal(err)
		}
	}
	if rec, vmErr := w.VM(la, "s1"); vmErr != nil || !rec.Unmade {
		t.Fatalf("the marked record is %+v, %v", rec, vmErr)
	}
	_, err = w.Admitted(la, "s1", 3)
	wantRefusal(t, "the admission of a standing generation that made nothing", err, ErrUnmade)
	if err = w.Destroy(la, "s1", 3); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, "a mark for a generation that was retired", w.Unmade(la, "s1", 3, id), ErrNoSuchSession)

	w = a.open()
	la, lb = a.link(w), b.link(w)
	rec, err := w.Ended(la, "s1", 3)
	if err != nil || !rec.Unmade || rec.Grant != id || rec.Generation != 3 {
		t.Errorf("the retired generation after a restart is %+v, %v", rec, err)
	}
	_, err = w.Ended(lb, "s1", 3)
	wantRefusal(t, "the retired generation on another team's link", err, ErrNoSuchSession)
	_, err = w.Admitted(la, "s1", 3)
	wantRefusal(t, "the admission of a generation that made nothing", err, ErrUnmade)
	// The statement is still a repeat and nothing new.
	if made, repeatErr := w.CreateUnderOrder(la, doc, r, vectorNow); repeatErr != nil || !made.Repeat {
		t.Errorf("the statement of the create that made nothing, sent again: %+v, %v", made, repeatErr)
	}
	again, _ := a.made(UnderOrder, 4, r, 3, 2)
	_, err = w.CreateUnderOrder(la, again, r, vectorNow)
	wantRefusal(t, "another create at the generation that made nothing", err, ErrGrant)
}

// A generation that made nothing is journaled as any other: its create,
// then one end when it is retired, with the record held in between. The
// mark adds no event and the end is not journaled twice.
func TestAnUnmadeGenerationIsJournaledAsCreatedThenEndedOnce(t *testing.T) {
	v := newInventoryWorld(t)
	w := v.start(true)
	v.serve(w)
	l := v.link(w)
	v.create(w, l, "s1", 1, 1, vectorNow)
	if err := w.Unmade(l, "s1", 1, fmt.Sprintf("create%010d", 1)); err != nil {
		t.Fatal(err)
	}
	events := func() []string {
		var types []string
		for _, e := range w.state.Inventory.Events {
			types = append(types, e.Type)
		}
		return types
	}
	if got := events(); !slices.Equal(got, []string{inventoryv1.EventCreate}) || len(w.Residents()) != 1 {
		t.Fatalf("before it is retired the journal holds %v, with %d records", got, len(w.Residents()))
	}
	if err := w.Destroy(l, "s1", 1); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, "a second retirement", w.Destroy(l, "s1", 1), ErrNoSuchSession)
	if got := events(); !slices.Equal(got, []string{inventoryv1.EventCreate, inventoryv1.EventEnd}) || len(w.Residents()) != 0 {
		t.Errorf("once it is retired the journal holds %v, with %d records", got, len(w.Residents()))
	}
}

func TestUnmadeAfterInventorySettlement(t *testing.T) {
	v := newInventoryWorld(t)
	w := v.start(true)
	v.serve(w)
	l := v.link(w)
	v.create(w, l, "s1", 1, 1, vectorNow)
	h := posted(t, v.capture(w, 0), inventoryv1.Applied{})
	if err := w.InventorySending(h); err != nil {
		t.Fatal(err)
	}
	wantApplied(t, "first create", w, h.Settled(), true)
	const id = "create0000000001"
	check := func(marked bool) {
		t.Helper()
		rec, err := w.VM(l, "s1")
		if err != nil || rec.Unmade != marked || rec.Grant != id {
			t.Fatalf("standing create = %+v, %v", rec, err)
		}
		c := v.capture(w, 1)
		if c.Cursor != 1 || len(c.Snapshot.Events) != 0 || len(c.Snapshot.Holdings) != 1 || c.Snapshot.Holdings[0].Identity != underOrder(vectorTeam, "s1", 1, 1) {
			t.Fatalf("inventory after settlement = %+v", c)
		}
	}
	*v.failing = true
	err := w.Unmade(l, "s1", 1, id)
	*v.failing = false
	if err == nil {
		t.Fatal("mark succeeded without a save")
	}
	check(false)
	w = v.start(true)
	l = v.link(w)
	check(false)
	for range 2 {
		if err := w.Unmade(l, "s1", 1, id); err != nil {
			t.Fatal(err)
		}
		w = v.start(true)
		l = v.link(w)
		check(true)
	}
	if err := w.Destroy(l, "s1", 1); err != nil {
		t.Fatal(err)
	}
	v.create(w, l, "s1", 2, 2, vectorNow)
	wantRefusal(t, "earlier create", w.Unmade(l, "s1", 1, id), ErrGeneration)
	if rec, err := w.VM(l, "s1"); err != nil || rec.Generation != 2 || rec.Unmade {
		t.Fatalf("next create = %+v, %v", rec, err)
	}
	c := v.capture(w, 1)
	if len(c.Snapshot.Holdings) != 1 || c.Snapshot.Holdings[0].Generation != 2 || len(c.Snapshot.Events) != 2 || c.Snapshot.Events[0].Type != inventoryv1.EventEnd || c.Snapshot.Events[1].Type != inventoryv1.EventCreate {
		t.Fatalf("inventory after next create = %+v", c)
	}
}
