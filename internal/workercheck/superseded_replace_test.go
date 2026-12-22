package workercheck

import (
	"crypto/ed25519"
	"errors"
	"testing"
	"time"
)

// A controller with another key does not take a displaced VM out of the
// machine's records by creating the same session anew: the record stays
// the earlier controller's, counted and behind, until it is removed for
// what it is. The controller that made it, linked at the team's epoch
// with its own key, makes the session's next generation as before.
func TestANewKeysCreateDoesNotReplaceADisplacedVM(t *testing.T) {
	s, _, w, _ := twoMade(t)
	raised := t0.Add(time.Minute)
	later, err := s.linkAs(w, otherKey(), 2, raised)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err = w.Create(later, s.grantAs(t, 20, otherKey(), 2, "s1", 2), ask("s1"), t0); !errors.Is(err, ErrDisplaced) {
			t.Fatalf("the new controller's create of a displaced session = %v", err)
		}
	}
	wantCounted(t, "after the new controller's create", w, "s1", "s2")
	wantBehind(t, "after the new controller's create", w, 2, raised, false, "s1", "s2")

	zero := make([]byte, ed25519.PublicKeySize)
	own, err := s.linkAs(w, zero, 2, raised)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Create(own, s.grantAs(t, 21, zero, 2, "s1", 2), ask("s1"), t0); err != nil {
		t.Fatalf("the create of its own session's next generation by the controller that made it: %v", err)
	}
	if record, readErr := w.VM(own, "s1"); readErr != nil || record.Generation != 2 {
		t.Fatalf("the session's record is %+v, %v; want its own controller's generation 2", record, readErr)
	}
}
