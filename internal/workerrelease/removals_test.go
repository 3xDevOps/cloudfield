package workerrelease

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func removals(t *testing.T, dir string) *Removals {
	t.Helper()
	r, err := OpenRemovals(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestARemovalIsKeptOnlyAfterItsDecision(t *testing.T) {
	op, _ := captured()
	dir := t.TempDir()
	r := removals(t, dir)

	if c, err := r.Removed(op); err == nil {
		t.Fatalf("a removal with no decision was kept: %+v", c)
	}
	if c, found, err := r.Confirmed(op); found || err != nil {
		t.Fatalf("before a decision: %+v, %v, %v", c, found, err)
	}
	if err := r.Decide(op, "instance-1"); err != nil {
		t.Fatal(err)
	}
	if instance, found, err := r.Decided(op); instance != "instance-1" || !found || err != nil {
		t.Fatalf("the decision: %q, %v, %v", instance, found, err)
	}
	if c, found, err := r.Confirmed(op); found || err != nil {
		t.Fatalf("a decision alone confirmed: %+v, %v, %v", c, found, err)
	}
	want, _ := confirm(op)
	if c, err := r.Removed(op); c != want || err != nil {
		t.Fatalf("the removal: %+v, %v", c, err)
	}

	// A new process finds both, and keeping either again changes nothing.
	r = removals(t, dir)
	before := files(t, dir)
	if err := r.Decide(op, "instance-1"); err != nil {
		t.Fatal(err)
	}
	if c, err := r.Removed(op); c != want || err != nil {
		t.Fatalf("the removal again: %+v, %v", c, err)
	}
	if c, found, err := r.Confirmed(op); c != want || !found || err != nil {
		t.Fatalf("reopened: %+v, %v, %v", c, found, err)
	}
	if after := files(t, dir); !reflect.DeepEqual(after, before) || len(after) != 2 {
		t.Fatalf("the folder holds %v, and held %v", after, before)
	}
}

func TestADecisionIsOfOneOperationAndOneInstance(t *testing.T) {
	op, inv := captured()
	r := removals(t, t.TempDir())
	if err := r.Decide(op, ""); err == nil {
		t.Fatal("a decision for no instance was kept")
	}
	if err := r.Decide(op, "instance-1"); err != nil {
		t.Fatal(err)
	}
	if err := r.Decide(op, "instance-2"); err == nil {
		t.Fatal("the id took a second instance")
	}

	changes := map[string]func(*Operation){
		"epoch":      func(o *Operation) { o.Epoch++ },
		"wake":       func(o *Operation) { o.Wake++ },
		"generation": func(o *Operation) { o.Request.Generation++ },
		"team":       func(o *Operation) { o.Request.Team = "team-b" },
		"admission":  func(o *Operation) { o.Request.Admission.Seq++ },
		"receipt":    func(o *Operation) { o.Request.Receipts[0].At = o.Request.Receipts[0].At.Add(time.Second) },
		"inventory": func(o *Operation) {
			other := inv
			other.Wake++
			bind(o, other)
		},
	}
	for name, change := range changes {
		other, _ := captured()
		change(&other)
		if err := r.Decide(other, "instance-1"); err == nil {
			t.Errorf("%s: the id took another operation", name)
		}
		if _, found, err := r.Decided(other); found || err == nil {
			t.Errorf("%s: another operation reads as decided: %v, %v", name, found, err)
		}
		if _, err := r.Removed(other); err == nil {
			t.Errorf("%s: another operation's removal was kept", name)
		}
		if _, found, err := r.Confirmed(other); found || err == nil {
			t.Errorf("%s: another operation reads as confirmed: %v, %v", name, found, err)
		}
	}
	if instance, found, err := r.Decided(op); instance != "instance-1" || !found || err != nil {
		t.Fatalf("the decision after the refusals: %q, %v, %v", instance, found, err)
	}
}

func TestADamagedDecisionDecidesNothing(t *testing.T) {
	op, _ := captured()
	dir := t.TempDir()
	r := removals(t, dir)
	if err := r.Decide(op, "instance-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Removed(op); err != nil {
		t.Fatal(err)
	}
	cut(t, r.path(op.ID, ".decision"))
	if _, found, err := r.Decided(op); found || err == nil {
		t.Fatalf("a cut decision: %v, %v", found, err)
	}
	if _, found, err := r.Confirmed(op); found || err == nil {
		t.Fatalf("a removal over a cut decision: %v, %v", found, err)
	}
}

func TestAControllersRecordsAreNoWorkersAndAWorkersNoControllers(t *testing.T) {
	op, inv := captured()
	dir := t.TempDir()
	d := open(t, dir)
	if _, err := d.Deliver(t.Context(), op, inv, (&link{}).send); err != nil {
		t.Fatal(err)
	}
	r := removals(t, dir)
	if _, found, err := r.Decided(op); found || err != nil {
		t.Fatalf("a delivered operation reads as decided: %v, %v", found, err)
	}
	if _, found, err := r.Confirmed(op); found || err != nil {
		t.Fatalf("a controller's confirmation reads as a removal: %v, %v", found, err)
	}

	other := t.TempDir()
	r = removals(t, other)
	if err := r.Decide(op, "instance-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Removed(op); err != nil {
		t.Fatal(err)
	}
	if c, err := open(t, other).Confirmed(op); err == nil {
		t.Fatalf("a worker's removal reads as a controller's confirmation: %+v", c)
	}
	// The same bytes under the other's name are still not the other's.
	for worker, controller := range map[string]string{".decision": ".operation", ".removal": ".confirmation"} {
		b, err := os.ReadFile(r.path(op.ID, worker))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(other, filepath.Base(r.path(op.ID, controller))), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if c, err := open(t, other).Confirmed(op); err == nil {
		t.Fatalf("a worker's records under a controller's names confirm: %+v", c)
	}
}
