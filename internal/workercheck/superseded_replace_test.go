package workercheck

import (
	"testing"
	"time"
)

// A controller with another key does not take an earlier controller's VM
// out of the machine's records by creating the same session anew: the
// record stays the earlier one's, counted and behind, until it is removed
// for what it is.
func TestANewKeysCreateDoesNotReplaceAnEarlierControllersVM(t *testing.T) {
	s, _, w, _ := twoMade(t)
	raised := t0.Add(time.Minute)
	later, err := s.linkAs(w, otherKey(), 2, raised)
	if err != nil {
		t.Fatal(err)
	}
	made, err := w.Create(later, s.grantAs(t, 20, otherKey(), 2, "s1", 2), ask("s1"), t0)
	if err == nil {
		t.Errorf("the new controller's create of the earlier one's session was admitted: %+v", made)
	}
	wantCounted(t, "after the new controller's create", w, "s1", "s2")
	wantBehind(t, "after the new controller's create", w, 2, raised, false, "s1", "s2")
}
