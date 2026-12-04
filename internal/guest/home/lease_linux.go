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

// leaseTick is the unit the silence is counted in. Counting ticks, not
// reading a clock, keeps a stopped or frozen service from lapsing its
// guest's locks on resume: a ticker drops the ticks it could not deliver.
const leaseTick = time.Second

// lease counts each tick until stop closes.
func (s *server) lease(ticks <-chan time.Time, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-ticks:
			s.tick()
		}
	}
}

// tick counts one leaseTick of silence. From LockLease on, it ends every
// lock the VM holds or a call waits for, as one change of the lock state:
// one lock_seq and a new generation.
func (s *server) tick() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.silent++
	held := len(s.locks.records) + len(s.locks.flocks)
	if s.silent < int(LockLease/leaseTick) || held == 0 && s.waiting.Load() == 0 {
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
