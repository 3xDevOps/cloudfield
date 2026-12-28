package home

import (
	"context"
	"log/slog"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// recoverCut bounds one wait of a recovery for the calls out: after it the
// driver cancels the wait slices out again, and waits again.
const recoverCut = time.Second

// recoverLosses runs the recovery of each loss the lock table reports
// until it ends, for as long as the mount is served.
func (fsys *filesystem) recoverLosses() {
	for range fsys.locks.losses {
		for !fsys.recoverRound() {
		}
	}
}

// recoverRound runs one round of a recovery and reports whether none runs
// after it. It cancels the attempts of the wait slices out, as an
// interrupt does, so that the service ends them and their repeats are
// answered: the recovery waits for round trips, not for a slice. It fences
// what the table decides, logging each file, then sends the retakes one by
// one.
func (fsys *filesystem) recoverRound() bool {
	t := fsys.locks
	if !t.inRecovery() {
		return true
	}
	fsys.sliceCancels.Range(func(_, cancel any) bool {
		cancel.(context.CancelFunc)()
		return true
	})
	ctx, cancel := context.WithTimeout(context.Background(), recoverCut)
	fence, retakes, err := t.recover(ctx)
	cancel()
	if err != nil {
		return false
	}
	why := t.cause()
	for _, file := range fence {
		logFence(fsys.pathOf(file), why)
	}
	for i := range retakes {
		fsys.retake(&retakes[i])
	}
	return t.recovered()
}

// retake sends rt, a non-waiting read lock, through its handle until the
// table decides it ended; a handle the service no longer holds is reopened
// first. A retake whose file was fenced since it began is not sent.
func (fsys *filesystem) retake(rt *lockRetake) {
	share := rt.id.share
	req := &guestpb.HomeLockRequest{
		Handle: &guestpb.HomeHandle{Id: rt.h, Node: rt.id.node, Share: &share},
		Owner:  rt.id.owner, Type: unix.F_RDLCK, Start: rt.start, End: rt.end, Pid: rt.pid, Flock: rt.flock,
	}
	for !fsys.locks.unsent(rt) {
		r, run, refused := lockOp(context.Background(), fsys, false, func(ctx context.Context, opts ...grpc.CallOption) (*guestpb.HomeErrnoReply, error) {
			return fsys.api.Lock(ctx, req, opts...)
		})
		again, why := fsys.locks.retook(rt, answerOf(r, run), refused, func() syscall.Errno {
			f, ok := fsys.files.Load(rt.h)
			if !ok {
				return syscall.EBADF
			}
			return f.(*file).getattr(context.Background())
		})
		if why != "" {
			logFence(fsys.pathOf(fileKey{rt.id.share, rt.id.node}), why)
		}
		if !again {
			return
		}
	}
}

// pathOf names a file by the path of a handle of it.
func (fsys *filesystem) pathOf(key fileKey) (p string) {
	fsys.files.Range(func(_, f any) bool {
		if fh := f.(*file); fh.share == key.share && fh.handle.GetNode() == key.node {
			p = fh.path()
			return false
		}
		return true
	})
	return p
}

// logFence writes the console line of a fenced file.
func logFence(path, why string) {
	slog.Warn("guest: home file fenced", "path", path, "cause", why)
}
