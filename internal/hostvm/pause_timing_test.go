package hostvm

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

type timedEngine struct{ *fakeEngine }

func (*timedEngine) CheckPause(_ context.Context, _ string, _ int64, check func(time.Time) (bool, error)) (bool, error) {
	return check(time.Unix(1, 0))
}

func TestPauseSampleAcrossReplacement(t *testing.T) {
	gens, err := openGenerations(filepath.Join(t.TempDir(), "generations.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{gens: gens, exact: true, engine: &timedEngine{&fakeEngine{}}}
	const run = "run-a"
	if err = gens.set(run, 7); err != nil {
		t.Fatal(err)
	}
	called := false
	check := func(time.Time) (bool, error) {
		called = true
		return true, nil
	}
	if ok, err := s.CheckPause(t.Context(), run, 8, check); ok || called || err != nil {
		t.Fatalf("other generation: %t, %v", ok, err)
	}
	if ok, err := s.CheckPause(t.Context(), run, 7, check); !ok || !called || err != nil {
		t.Fatalf("current generation: %t, %v", ok, err)
	}
	ok, err := s.CheckPause(t.Context(), run, 7, func(time.Time) (bool, error) {
		if err := gens.forget(run); err != nil {
			return false, err
		}
		return true, gens.set(run, 7)
	})
	if ok || err != nil {
		t.Fatalf("replacement: %t, %v", ok, err)
	}
}
