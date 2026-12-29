package hostvm

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
)

type stoppingEngine struct {
	*fakeEngine
	commit func(string)
}

func (*stoppingEngine) ObservePause(context.Context, string, int64) (vm.Pause, error) {
	panic("unexpected observation")
}

func (e *stoppingEngine) StopPaused(_ context.Context, key string, _ vm.Pause, acquire func() (func(), error)) (bool, error) {
	release, err := acquire()
	if release == nil {
		return false, err
	}
	defer release()
	e.commit(key)
	return true, nil
}

func TestPausedStopOwnership(t *testing.T) {
	path := filepath.Join(t.TempDir(), "generations.json")
	gens, err := openGenerations(path)
	if err != nil {
		t.Fatal(err)
	}
	const run = "run-a"
	if err = gens.set(run, 7); err != nil {
		t.Fatal(err)
	}
	commits := 0
	engine := &stoppingEngine{commit: func(key string) {
		if key != teamA.String()+"-"+run {
			t.Errorf("key %q", key)
		}
		if gens.mu.TryLock() {
			gens.mu.Unlock()
			t.Error("generation released before commit")
		}
		commits++
	}}
	service := func(g *generations) *Service {
		return &Service{gens: g, exact: true, engine: scopedEngine{scope: scope{teamA}, engine: engine}}
	}
	s := service(gens)
	p := PausedVM{owner: s, run: run, mark: gens.mark(run)}
	reopened, err := openGenerations(path)
	if err != nil {
		t.Fatal(err)
	}
	other := service(reopened)
	if got, err := other.ObservePause(t.Context(), run, 7); err != nil || !got.Since().IsZero() {
		t.Fatalf("restart: %v", err)
	}
	if ok, err := other.StopPaused(t.Context(), p, func(context.Context) (bool, error) { t.Fatal("other owner"); return false, nil }); ok || err != nil {
		t.Fatalf("owner: %t %v", ok, err)
	}
	unavailable := errors.New("unavailable")
	for _, keep := range []func(context.Context) (bool, error){
		nil,
		func(context.Context) (bool, error) { return true, nil },
		func(context.Context) (bool, error) { return false, unavailable },
		func(ctx context.Context) (bool, error) {
			if _, ok := ctx.Deadline(); !ok {
				t.Error("missing deadline")
			}
			done := make(chan error, 1)
			go func() { done <- gens.set(run, 7) }()
			return false, <-done
		},
	} {
		if ok, err := s.StopPaused(t.Context(), p, keep); ok || err != nil && !errors.Is(err, unavailable) {
			t.Fatalf("declined: %t %v", ok, err)
		}
	}
	if commits != 0 {
		t.Fatal("unexpected commit")
	}
	p.mark = gens.mark(run)
	if ok, err := s.StopPaused(t.Context(), p, func(context.Context) (bool, error) { return false, nil }); !ok || err != nil || commits != 1 {
		t.Fatalf("stop: %t %v commits %d", ok, err, commits)
	}
}
