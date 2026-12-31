package workercheck

import (
	"fmt"
	"testing"
	"time"
)

// A team spends so many names and no more, another team's names are its
// own, and a name is forgotten once no create of it can come any more.
func TestASpentSignInIsKeptForItsTeamWithinABound(t *testing.T) {
	a := newVectorWorld(t, "w1")
	b := a
	b.team = "tmnopqrstuvwx"
	w := a.open()
	a.serve(w)
	b.serve(w)
	la, lb := a.link(w), b.link(w)
	name := func(i int) string { return fmt.Sprintf("%032d", i) }
	wantRefusal(t, "a session's name", w.SpendAttempt(la, "run-1", vectorNow), ErrNoSuchSession)
	if err := w.SpendAttempt(la, name(0), vectorNow); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < maxSpentSignIns; i++ {
		w.state.SpentSignIns[a.team+"/"+name(i)] = vectorNow
	}
	if err := w.SpendAttempt(la, name(0), vectorNow); err != nil {
		t.Errorf("a name spent before = %v", err)
	}
	wantRefusal(t, "one name too many", w.SpendAttempt(la, name(maxSpentSignIns), vectorNow), ErrSpentFull)
	if err := w.SpendAttempt(lb, name(0), vectorNow); err != nil {
		t.Errorf("another team's name = %v", err)
	}
	if err := w.SpendAttempt(la, name(maxSpentSignIns), vectorNow.Add(spentSignInLife+time.Second)); err != nil {
		t.Errorf("a name spent once the others are old = %v", err)
	}
	if len(w.state.SpentSignIns) != 1 {
		t.Errorf("%d names are kept, want the last alone", len(w.state.SpentSignIns))
	}
}
