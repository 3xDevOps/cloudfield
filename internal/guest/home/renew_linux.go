package home

import (
	"context"
	"log/slog"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// renewing starts the renewer for as long as the mount is served and
// returns once its claim of the service is answered, or given up after
// callTimeout: until then no program of the VM runs that could claim it
// first.
func (fsys *filesystem) renewing(served <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	ticks := time.NewTicker(LockRenewInterval)
	go func() {
		<-served
		cancel()
		ticks.Stop()
	}()
	claimed := make(chan struct{})
	go fsys.renewer(ctx, ticks.C, claimed)
	<-claimed
}

// renewer claims the service for this boot, which makes it the one boot
// whose lock calls the service runs, and closes claimed. Then, until ctx
// ends, it renews the lease of the VM's locks at each tick while the lock
// table holds or waits for a lock, whatever other lock calls were sent, and
// claims each new run of the service that ops.hear reports.
func (fsys *filesystem) renewer(ctx context.Context, ticks <-chan time.Time, claimed chan<- struct{}) {
	claim, cancel := context.WithTimeout(ctx, callTimeout)
	fsys.renew(claim)
	cancel()
	close(claimed)
	for {
		select {
		case <-ctx.Done():
			return
		case <-fsys.ops.claims:
			fsys.renew(ctx)
		case <-ticks:
			if fsys.locks.holding() {
				fsys.renew(ctx)
			}
		}
	}
}

// renew sends one LockRenew, repeated as a lock operation is until it is
// answered or ctx ends, and hands the answer's lock_seq and lock_gen to the
// table: a newer generation starts a recovery. It takes no slot: the
// renewer alone sends it, one at a time, on the one stream of the service's
// maxStreams that otherCalls and maxWaiters leave. The service runs every
// LockRenew that reaches it, keeps no result of it and never answers it
// EINPROGRESS, so each answer is a renewal; ENOLCK means another boot
// claimed the service first.
func (fsys *filesystem) renew(ctx context.Context) {
	n, heard := fsys.ops.begin()
	defer fsys.ops.end(n)
	for attempt := 1; ; attempt++ {
		var md metadata.MD
		actx, cancel := context.WithTimeout(ctx, callTimeout)
		r, err := fsys.api.LockRenew(fsys.ops.outgoing(actx, n, attempt, heard), &guestpb.HomeLockRenewRequest{}, grpc.Header(&md))
		cancel()
		if err == nil {
			var run string
			if s := md.Get(ServiceKey); len(s) == 1 {
				run = s[0]
			}
			fsys.locks.heard(run, r.GetLockSeq(), r.GetLockGen())
			if errno := syscall.Errno(r.GetErrno()); errno != 0 {
				slog.Warn("guest: home file service refused the lock lease's renewal", "error", errno)
			}
			return
		}
		if ctx.Err() != nil {
			slog.Warn("guest: home file service: the lock lease was not renewed", "error", err)
			return
		}
		time.Sleep(repeatPause)
	}
}
