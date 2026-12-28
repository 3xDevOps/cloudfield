package workerplacement

import (
	"math"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
)

// The view counts epochs and orders without a sign and a statement with
// one: a number that is not the same in both is refused, never wrapped.
func TestOrderNumbersCrossOnlyWhenTheyAreTheSameInBoth(t *testing.T) {
	row := workeradmission.Entry{Worker: workerX, Action: workeradmission.Assign, OrderEpoch: 7, OrderSeq: 4, OrderRef: refX}
	a, err := assignment(workerX, row)
	if err != nil || a != (Assignment{Worker: workerX, Epoch: 7, Seq: 4, Ref: refX}) {
		t.Fatalf("assignment = %+v, %v", a, err)
	}
	back, err := entry(a)
	if err != nil || back != row {
		t.Fatalf("entry = %+v, %v", back, err)
	}
	for name, edit := range map[string]func(*workeradmission.Entry){
		"another worker":      func(e *workeradmission.Entry) { e.Worker = workerY },
		"a withdrawal":        func(e *workeradmission.Entry) { e.Action = workeradmission.Withdraw },
		"residents only":      func(e *workeradmission.Entry) { e.ResidentOnly = true },
		"epoch zero":          func(e *workeradmission.Entry) { e.OrderEpoch = 0 },
		"order zero":          func(e *workeradmission.Entry) { e.OrderSeq = 0 },
		"an epoch past int64": func(e *workeradmission.Entry) { e.OrderEpoch = math.MaxInt64 + 1 },
		"an order past int64": func(e *workeradmission.Entry) { e.OrderSeq = math.MaxUint64 },
	} {
		e := row
		edit(&e)
		if _, err = assignment(workerX, e); err == nil {
			t.Errorf("a row of %s was taken for an assignment", name)
		}
	}
	for name, edit := range map[string]func(*Assignment){
		"epoch zero":       func(a *Assignment) { a.Epoch = 0 },
		"a negative epoch": func(a *Assignment) { a.Epoch = -1 },
		"order zero":       func(a *Assignment) { a.Seq = 0 },
		"a negative order": func(a *Assignment) { a.Seq = math.MinInt64 },
	} {
		edited := a
		edit(&edited)
		if _, err = entry(edited); err == nil {
			t.Errorf("an assignment at %s was taken for a row", name)
		}
	}
	whole := Scope{Operator: "o", Cell: "c1", Team: teamA, Controller: "k", Epoch: 7}
	s, err := admissionScope(whole)
	if err != nil || s != (workeradmission.Scope{Operator: "o", Cell: "c1", Team: teamA, ControllerKey: "k", Epoch: 7}) {
		t.Fatalf("admissionScope = %+v, %v", s, err)
	}
	whole.Epoch = -7
	if _, err = admissionScope(whole); err == nil {
		t.Error("a scope at a negative epoch was taken")
	}
}
