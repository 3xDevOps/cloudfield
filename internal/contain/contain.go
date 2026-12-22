// Package contain runs the work of one session, connection or request so
// that a run-time failure of it ends that work alone. A failure is always
// logged with its stack, and the owner of the work is told, so that it can
// put the session in a state that says so.
//
// Work the whole server depends on does not belong here: its failure ends
// the process.
package contain

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"runtime/debug"
	"slices"
	"sync"
	"time"
)

// Run runs work once. When work fails at run time, Run logs what was
// running, the id it ran for, the failure and its stack, and calls failed,
// unless nil, with the failure as an error. failed runs after work's
// deferred calls, so a lock work releases in one is free. A failure of
// failed itself is logged and goes no further.
//
// runtime.Goexit and http.ErrAbortHandler pass through. The caller holds no
// lock given to Guard.
func Run(what, id string, work func(), failed func(error)) {
	defer func() {
		value := recover()
		if value == nil {
			return
		}
		if err, ok := value.(error); ok && errors.Is(err, http.ErrAbortHandler) {
			panic(value)
		}
		err := failure(value)
		slog.Error("contain: work failed", "work", what, "id", id, "error", err, "stack", string(debug.Stack()))
		requireFree(what, err)
		if failed != nil {
			Run(what+": after its failure", id, func() { failed(err) }, nil)
		}
	}()
	work()
}

// Go is Run on a goroutine of its own.
func Go(what, id string, work func(), failed func(error)) {
	go Run(what, id, work, failed)
}

// Call is Run for work that returns an error: a run-time failure of work is
// the error Call returns.
func Call(what, id string, work func() error) (err error) {
	Run(what, id, func() { err = work() }, func(failure error) { err = failure })
	return err
}

func failure(value any) error {
	if err, ok := value.(error); ok {
		return err
	}
	return fmt.Errorf("%v", value)
}

var (
	guardMu sync.Mutex
	guarded = map[sync.Locker]bool{}
	// freeWithin is long past any time a guarded lock is held.
	freeWithin = time.Minute
)

// Guard names a lock that every session's work needs. Work that fails must
// leave it free: a failure that does not ends the process, since no other
// session could go on. release takes the lock off the list.
func Guard(mu sync.Locker) (release func()) {
	guardMu.Lock()
	defer guardMu.Unlock()
	guarded[mu] = true
	return func() {
		guardMu.Lock()
		defer guardMu.Unlock()
		delete(guarded, mu)
	}
}

func requireFree(what string, err error) {
	guardMu.Lock()
	locks := slices.Collect(maps.Keys(guarded))
	guardMu.Unlock()
	free := make(chan struct{}, len(locks))
	for _, mu := range locks {
		go func() {
			mu.Lock()
			defer mu.Unlock()
			free <- struct{}{}
		}()
	}
	timer := time.NewTimer(freeWithin)
	defer timer.Stop()
	for range locks {
		select {
		case <-free:
		case <-timer.C:
			// On its own goroutine, where no caller contains it.
			go func() { panic(fmt.Errorf("contain: %s left a lock every session needs locked: %w", what, err)) }()
			select {}
		}
	}
}
