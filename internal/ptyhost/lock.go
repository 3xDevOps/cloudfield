package ptyhost

import (
	"context"
	"sync"
)

// sessionLock is a mutex whose waiters can leave with their context. Waiters
// get it in the order they came.
type sessionLock struct {
	once sync.Once
	held chan struct{}
}

func (l *sessionLock) gate() chan struct{} {
	l.once.Do(func() { l.held = make(chan struct{}, 1) })
	return l.held
}

func (l *sessionLock) Lock() { l.gate() <- struct{}{} }

func (l *sessionLock) LockContext(ctx context.Context) error {
	select {
	case l.gate() <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *sessionLock) Unlock() { <-l.gate() }
