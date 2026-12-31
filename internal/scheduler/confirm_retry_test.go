package scheduler

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type failingConfirmation struct {
	store.Store
	failures, calls int
}

func (f *failingConfirmation) ConfirmRoomMessage(_ context.Context, id string) error {
	f.calls++
	if f.calls <= f.failures {
		return errors.New("write failed")
	}
	return nil
}

func TestConfirmRetriesOnlyAFailedWriteOnce(t *testing.T) {
	for failures, want := range []int{1, 2, 2} {
		db := &failingConfirmation{failures: failures}
		s := &Scheduler{}
		s.cfg.Store = db
		s.confirm("message")
		if db.calls != want {
			t.Errorf("after %d failures got %d writes, want %d", failures, db.calls, want)
		}
	}
}
