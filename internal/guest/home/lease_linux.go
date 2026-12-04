package home

import (
	"context"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// LockLease is how long the service keeps the locks of a guest it has not
// heard a lock call from. It is hostproto.Grace, within which a host and
// its primary must hear each other for their link to count as up;
// docs/vm-guest.md states the pair.
const LockLease = 30 * time.Second

// LockRenewInterval is how often a guest that holds or waits for a lock
// sends a lock call, LockRenew when it has nothing else to send.
const LockRenewInterval = 10 * time.Second

// The silence is counted in leaseTicks, not read from a clock: a ticker
// drops the ticks it could not deliver, so a service that stalled counts at
// most one for the stall. A gap over leaseStall between two ticks it
// handles is its own stall, during which its guest's calls could not
// reach it, so no lapse comes until LockRenewInterval after the stall.
const (
	leaseTick  = time.Second
	leaseStall = 3 * leaseTick
	lapseTicks = int(LockLease / leaseTick)
)

// lease counts each tick until stop closes.
func (s *server) lease(ticks <-chan time.Time, stop <-chan struct{}, now func() time.Time) {
	for {
		select {
		case <-stop:
			return
		case <-ticks:
			s.tick(now)
		}
	}
}

// tick counts one leaseTick of silence. From LockLease on, it ends every
// lock the VM holds or a call waits for, as one change of the lock state:
// one lock_seq and a new generation. It reads the time once it holds s.mu:
// a tick's own value is when it was due, and a time read before the lock
// misses a stall spent waiting for it.
func (s *server) tick(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := now()
	if !s.lastTick.IsZero() && at.Sub(s.lastTick) > leaseStall {
		s.notBefore = at.Add(LockRenewInterval)
	}
	s.lastTick = at
	s.silent++
	held := len(s.locks.records) + len(s.locks.flocks)
	if s.silent < lapseTicks || at.Before(s.notBefore) || held == 0 && s.waiting.Load() == 0 {
		return
	}
	s.locks.close()
	s.lockSeq++
	s.lockGen++
	slog.Warn("home: released the locks of a guest not heard from", "locks", held, "after", LockLease)
}

// renew starts the silence again and returns the generation of the locks.
func (s *server) renew() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.silent = 0
	return s.lockGen
}

func (s *server) LockRenew(context.Context, *guestpb.HomeLockRenewRequest) (*guestpb.HomeErrnoReply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.silent = 0
	s.lockSeq++
	return &guestpb.HomeErrnoReply{LockSeq: s.lockSeq, LockGen: s.lockGen}, nil
}
