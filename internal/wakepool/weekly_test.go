package wakepool

import (
	"math"
	"testing"
	"time"
)

func TestWeekCountsAWaitOverOneSecondAsSlow(t *testing.T) {
	var w Week
	for _, wait := range []time.Duration{0, time.Second, time.Second + 1, time.Hour} {
		var err error
		if w, err = w.Add(wait); err != nil {
			t.Fatal(err)
		}
	}
	if w != (Week{Wakes: 4, Slow: 2}) {
		t.Fatalf("week is %+v, want 4 wakes with 2 slow", w)
	}
	if _, err := w.Add(-1); err == nil {
		t.Error("a negative wait was counted")
	}
	if _, err := (Week{Wakes: math.MaxUint64}).Add(0); err == nil {
		t.Error("a full count took one more")
	}
}

func TestStep(t *testing.T) {
	for _, tc := range []struct {
		name  string
		from  int64
		week  Week
		after int64
	}{
		{"under one in a hundred steps down", 500, Week{Wakes: 101, Slow: 1}, 400},
		{"over one in a hundred steps up", 500, Week{Wakes: 99, Slow: 1}, 600},
		{"exactly one in a hundred holds", 500, Week{Wakes: 100, Slow: 1}, 500},
		{"exactly one in a hundred holds at any size", 500, Week{Wakes: 700, Slow: 7}, 500},
		{"no wakes hold", 500, Week{}, 500},
		{"no slow wake steps down", 500, Week{Wakes: 1}, 400},
		{"every wake slow steps up", 500, Week{Wakes: 3, Slow: 3}, 600},
		{"the floor holds", 100, Week{Wakes: 1000}, 100},
		{"the ceiling holds", 1000, Week{Wakes: 10, Slow: 10}, 1000},
		{"a step down stops at the floor", 150, Week{Wakes: 1000}, 100},
		{"a step up stops at the ceiling", 950, Week{Wakes: 10, Slow: 10}, 1000},
		{"the largest counts compare exactly", 500, Week{Wakes: math.MaxUint64, Slow: math.MaxUint64 / 100}, 400},
		{"the largest counts over the line", 500, Week{Wakes: math.MaxUint64 - 15, Slow: math.MaxUint64/100 + 1}, 600},
	} {
		got, err := Allowance{Thousandths: tc.from, Week: 6}.Step(7, tc.week, true)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got != (Allowance{Thousandths: tc.after, Week: 7}) {
			t.Errorf("%s: %+v, want %d at week 7", tc.name, got, tc.after)
		}
	}
}

func TestStepTakesAWeekOnce(t *testing.T) {
	slow := Week{Wakes: 10, Slow: 10}
	a, err := Allowance{Thousandths: 500}.Step(3, slow, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, week := range []uint64{3, 2, 1} {
		again, stepErr := a.Step(week, slow, true)
		if stepErr != nil {
			t.Fatal(stepErr)
		}
		if again != a {
			t.Fatalf("week %d after week 3 gave %+v, want %+v unchanged", week, again, a)
		}
	}
	next, err := a.Step(5, slow, true)
	if err != nil {
		t.Fatal(err)
	}
	if next != (Allowance{Thousandths: 700, Week: 5}) {
		t.Fatalf("week 5 gave %+v, want 700 at week 5", next)
	}
}

func TestStepWhileOffTakesTheWeekAndKeepsTheAllowance(t *testing.T) {
	slow := Week{Wakes: 10, Slow: 10}
	off, err := Allowance{Thousandths: 500, Week: 2}.Step(3, slow, false)
	if err != nil {
		t.Fatal(err)
	}
	if off != (Allowance{Thousandths: 500, Week: 3}) {
		t.Fatalf("stepping while off gave %+v, want 500 at week 3", off)
	}
	same, err := off.Step(3, slow, true)
	if err != nil {
		t.Fatal(err)
	}
	if same != off {
		t.Fatalf("the week from before it was on gave %+v, want %+v unchanged", same, off)
	}
	next, err := off.Step(4, slow, true)
	if err != nil {
		t.Fatal(err)
	}
	if next != (Allowance{Thousandths: 600, Week: 4}) {
		t.Fatalf("the first week on gave %+v, want 600 at week 4", next)
	}
}

func TestStepRefusesBadInput(t *testing.T) {
	for name, tc := range map[string]struct {
		a     Allowance
		week  uint64
		count Week
	}{
		"allowance under the floor":  {Allowance{Thousandths: 99}, 1, Week{}},
		"allowance over the ceiling": {Allowance{Thousandths: 1001}, 1, Week{}},
		"week zero":                  {Allowance{Thousandths: 500}, 0, Week{}},
		"more slow than wakes":       {Allowance{Thousandths: 500}, 1, Week{Wakes: 1, Slow: 2}},
	} {
		for _, enabled := range []bool{true, false} {
			if _, err := tc.a.Step(tc.week, tc.count, enabled); err == nil {
				t.Errorf("%s (enabled %v): no error", name, enabled)
			}
		}
	}
}
