package workerpoint

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestATriggerWithNoIntervalAsksNothing(t *testing.T) {
	f := newTrial(t)
	listed := 0
	trigger := Trigger{Points: f.points(t), Awake: func(context.Context) ([]Session, error) {
		listed++
		return []Session{f.s}, nil
	}}
	for _, every := range []time.Duration{0, -time.Second} {
		trigger.Every = every
		done := make(chan error, 1)
		go func() { done <- trigger.Run(t.Context()) }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("a trigger with the interval %v went on running", every)
		}
	}
	// The zero value is off too, whatever else it lacks.
	if err := (Trigger{}).Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if listed != 0 || len(f.worker.requests) != 0 || len(f.log) != 0 {
		t.Fatalf("a trigger that is off listed %d times, asked the worker %d times and did %v", listed, len(f.worker.requests), f.log)
	}
	f.kept(t)
}

func TestATriggerTakesALivePointOfEachAwakeSessionAndGoesOnPastOneThatFails(t *testing.T) {
	f := newTrial(t)
	gone := f.s
	gone.Worker = "second"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rounds := 0
	trigger := Trigger{Points: f.points(t), Every: 5 * time.Millisecond, Awake: func(context.Context) ([]Session, error) {
		rounds++
		switch rounds {
		case 1:
			return nil, errors.New("the records cannot be read")
		case 2:
			return []Session{gone, f.s}, nil
		}
		// A point a round later is too soon, which ends nothing.
		if rounds == 4 {
			cancel()
		}
		return []Session{f.s}, nil
	}}
	done := make(chan error, 1)
	go func() { done <- trigger.Run(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the trigger did not end with its context")
	}
	points, err := f.db.StatePoints(t.Context(), f.s.Run)
	if err != nil || len(points) != 1 || !points[0].Live || points[0].Wake != 2 {
		t.Fatalf("points after four rounds = %+v, %v", points, err)
	}
	if rounds != 4 {
		t.Fatalf("the trigger listed its sessions %d times", rounds)
	}

	incomplete := Trigger{Points: f.points(t), Every: time.Millisecond}
	if err = incomplete.Run(t.Context()); err == nil {
		t.Fatal("a trigger with an interval and no list of sessions ran")
	}
}
