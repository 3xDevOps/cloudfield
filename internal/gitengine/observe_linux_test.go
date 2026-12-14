package gitengine

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// A host read that runs out of time stops its work at its deadline and
// frees the run's alternates lock, which evidence capture waits for, even
// while the checkout's new loose objects wait for their check.
func TestObserveFreesTheStoreAtItsDeadline(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	if _, err := e.ObserveRun(t.Context(), readerRun); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(checkout, "loose.txt"), "loose\n")
	runCheckoutGit(t, checkout, "add", "loose.txt")
	holdCheckTurns(t, e)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if seen, err := e.ObserveRun(ctx, readerRun); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("read while the loose objects wait = %+v, %v; want the caller's deadline", seen, err)
	}
	locks := e.storeLocksOf(readerRun)
	lockCtx, lockCancel := context.WithTimeout(t.Context(), time.Second)
	defer lockCancel()
	if err := locks.alternates.LockContext(lockCtx); err != nil {
		t.Fatalf("the alternates lock a second after the read's deadline: %v", err)
	}
	locks.alternates.Unlock()
}
