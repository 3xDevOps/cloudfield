package wakepool

import (
	"errors"
	"testing"
	"time"
)

func TestWakeQueueAfterRestart(t *testing.T) {
	busy := up(teamB, "busy")
	residents := []Resident{busy, sleeper(teamA, "cancel"), sleeper(teamA, "drop"), sleeper(teamA, "resume")}
	p := newPool(t, 1, 1000, residents...)
	cancel, drop, resume := wake(teamA, "cancel", 1), wake(teamA, "drop", 1), wake(teamA, "resume", 1)
	for _, a := range []Ask{cancel, drop, resume} {
		a.Now = t0.Add(5 * time.Second)
		if acquire(t, p, a).Admitted {
			t.Fatal("unexpected admission")
		}
	}
	waiting := p.Waiting()
	p, err := New(p.settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Restore(residents, nil, waiting); err != nil {
		t.Fatal(err)
	}
	if h, ok := p.Drop(drop.ID, 1); !ok || h.Abandoned(t0, t0.Add(12*time.Second)) != (Abandoned{drop.Hold, 12 * time.Second}) {
		t.Fatal(h, ok)
	}
	if _, ok := p.Drop(drop.ID, 1); ok {
		t.Fatal("duplicate drop")
	}
	if h, ok := p.CancelWake(cancel.Hold); !ok || h.Abandoned(t0, t0.Add(30*time.Second)) != (Abandoned{cancel.Hold, 30 * time.Second}) {
		t.Fatal(h, ok)
	}
	if _, ok := p.CancelWake(cancel.Hold); ok {
		t.Fatal("duplicate cancellation")
	}
	p.Sleep(busy.Hold, false)
	resume.Now = t0.Add(31 * time.Second)
	var week Week
	for range 2 {
		d := acquire(t, p, resume)
		if d.Measured {
			if d.Wait != 26*time.Second {
				t.Fatal(d)
			}
			var err error
			week, err = week.Add(d.Wait)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	p, err = New(p.settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Restore([]Resident{residents[1], {Hold: resume.Hold, State: Awake}}, []Hold{cancel.Hold, drop.Hold}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.CancelWake(cancel.Hold); ok {
		t.Fatal("cancelled again after restart")
	}
	if _, ok := p.Drop(drop.ID, 1); ok {
		t.Fatal("dropped again after restart")
	}
	if d := acquire(t, p, resume); !d.Again || d.Measured {
		t.Fatal(d)
	}
	if week != (Week{Wakes: 1, Slow: 1}) {
		t.Fatal(week)
	}
}

func TestCancelWakeAgainstAdmission(t *testing.T) {
	for range 50 {
		busy := up(teamB, "busy")
		p := newPool(t, 1, 1000, busy, sleeper(teamA, "race"))
		a := wake(teamA, "race", 1)
		acquire(t, p, a)
		p.Sleep(busy.Hold, false)
		done := make(chan bool)
		go func() { _, ok := p.CancelWake(a.Hold); done <- ok }()
		d, err := p.Acquire(a)
		if <-done {
			if !errors.Is(err, ErrStale) || d.Measured {
				t.Fatal(d, err)
			}
		} else if err != nil || !d.Measured || !acquire(t, p, a).Again {
			t.Fatal(d, err)
		}
	}
}
