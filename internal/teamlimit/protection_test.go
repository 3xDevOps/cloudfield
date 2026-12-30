package teamlimit

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

var _ ProtectionSource = (*store.DB)(nil)

type protectionFixture struct {
	keep bool
	err  error
}

func (f *protectionFixture) RunPauseProtection(_ context.Context, id domain.RunID, machine string, generation int64) (bool, error) {
	if id != "session" || machine != "worker" || generation != 1 {
		return false, store.ErrNotFound
	}
	return f.keep, f.err
}

func TestControllerProtectionIsReadAgain(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := &protectionFixture{}
	check := func(want bool, cause error) {
		t.Helper()
		keep, err := KeepPaused(ctx, f, "session", "worker", 1)
		if keep != want || !errors.Is(err, cause) || errors.Is(err, ErrPending) != (cause != nil) {
			t.Fatalf("keep %v, error %v; want %v, %v", keep, err, want, cause)
		}
	}
	check(false, nil)
	f.keep = true
	check(true, nil)
	f.keep = false
	f.err = errors.New("unavailable")
	check(true, f.err)
	f.err = nil
	cancel()
	check(true, context.Canceled)
}

func TestKeepPausedRequiresCompleteIdentity(t *testing.T) {
	for _, vm := range []struct {
		id         domain.RunID
		machine    string
		generation int64
	}{
		{"", "worker", 1},
		{"session", "", 1},
		{"session", "worker", 0},
		{"session", "worker", -1},
	} {
		keep, err := KeepPaused(t.Context(), nil, vm.id, vm.machine, vm.generation)
		if !keep || !errors.Is(err, ErrPending) {
			t.Fatalf("incomplete VM %+v: keep %v, error %v", vm, keep, err)
		}
	}
}
