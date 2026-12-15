package sshd

import (
	"context"
	"errors"
	"testing"
)

func (c carryPREnv) askLocks() int {
	c.srv.carryAsks.mu.Lock()
	defer c.srv.carryAsks.mu.Unlock()
	return len(c.srv.carryAsks.held)
}

// TestCarryAskLocksEndWithTheRun: the lock of a pull request's merge asks
// is kept only while an ask holds or waits for it.
func TestCarryAskLocksEndWithTheRun(t *testing.T) {
	c := newCarryPREnv(t, true)
	c.openCarriedPR(t)
	r := c.allowed(t)
	if n := c.askLocks(); n != 0 {
		t.Fatalf("%d ask locks after an ask, want 0", n)
	}
	c.github.snap.BaseRef = "dev"
	if _, err := c.srv.MergeCarriedPR(t.Context(), r); err == nil {
		t.Fatal("a tap on a request whose base changed merged")
	}
	if n := c.askLocks(); n != 0 {
		t.Fatalf("%d ask locks after a tap that asked again, want 0", n)
	}

	unlock, err := c.srv.carryAskLock(t.Context(), c.run.ID, r)
	if err != nil {
		t.Fatal(err)
	}
	left := errors.New("the caller left")
	ctx, leave := context.WithCancelCause(t.Context())
	leave(left)
	if _, err := c.srv.carryAskLock(ctx, c.run.ID, r); !errors.Is(err, left) {
		t.Fatalf("lock for a caller that left = %v, want %v", err, left)
	}
	if n := c.askLocks(); n != 1 {
		t.Fatalf("%d ask locks while one is held, want 1", n)
	}
	unlock()
	if n := c.askLocks(); n != 0 {
		t.Fatalf("%d ask locks after the last one is released, want 0", n)
	}
}
