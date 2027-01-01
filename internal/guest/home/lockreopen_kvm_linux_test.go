//go:build kvm

package home

import (
	"context"
	"errors"
	"math"
	"net"
	"os"
	"path"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// A new run of the file service holds none of the mount's handles: a lock
// call through a file opened before answers EBADFD, and the guest opens
// the handle again with Getattr naming its path and the handle. The lock
// is then taken through the open descriptor. A file replaced by a rename
// meanwhile answers ESTALE to that Getattr: the guest fences it, the lock
// call and a read through the old descriptor answer EIO, and the host
// keeps the new file. It needs no VM, only root for the FUSE mount, so it
// runs in make test-kvm.
func TestKVMHandleSurvivesANewServiceRun(t *testing.T) {
	dir := t.TempDir()
	share, mnt := filepath.Join(dir, "home"), filepath.Join(dir, "mnt")
	for _, d := range []string{share, mnt} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(share, name), []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := &restarting{t: t, share: share, socket: filepath.Join(dir, "home.sock"), stopped: make(chan struct{}), ended: make(chan struct{})}
	go r.serve()
	t.Cleanup(func() {
		close(r.stopped)
		r.mu.Lock()
		g := r.current
		r.mu.Unlock()
		g.Stop()
		<-r.ended
	})
	if err := mount(mnt, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", r.socket)
	}, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Unmount(mnt, unix.MNT_DETACH) })
	hostLocks := startHostLocker(t, filepath.Join(share, "a.txt"))
	fa, fb := openRW(t, filepath.Join(mnt, "0", "a.txt")), openRW(t, filepath.Join(mnt, "0", "b.txt"))

	r.mu.Lock()
	g := r.current
	r.mu.Unlock()
	g.Stop()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		r.mu.Lock()
		restarts := r.restarts
		r.mu.Unlock()
		if restarts == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the service did not start again within 10s")
		}
	}
	tmp := filepath.Join(share, "b.new")
	if err := os.WriteFile(tmp, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(share, "b.txt")); err != nil {
		t.Fatal(err)
	}
	// The guest hears the new run from a call that names no handle: heard
	// from the answer to a lock call, the call out counts as a lock possibly
	// held, which the new run lost, and every lock call waits for the
	// recovery G3 runs.
	var st unix.Statfs_t
	if err := unix.Statfs(filepath.Join(mnt, "0"), &st); err != nil {
		t.Fatal(err)
	}

	if err := fcntlLock(fa, unix.F_SETLK, unix.F_WRLCK); err != nil {
		t.Fatalf("a write lock through a descriptor opened before the new run = %v, want it taken", err)
	}
	if hostLocks.took("fcntl") {
		t.Error("a host process took the lock the reopened handle holds")
	}
	if _, err := fa.WriteAt([]byte("A"), 0); err != nil {
		t.Errorf("a write through the reopened handle = %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(share, "a.txt")); err != nil || string(got) != "Ald" {
		t.Errorf("a.txt on the host = %q, %v; want %q", got, err, "Ald")
	}

	if err := fcntlLock(fb, unix.F_SETLK, unix.F_WRLCK); !errors.Is(err, unix.EIO) {
		t.Errorf("a write lock through a descriptor of the replaced file = %v, want EIO", err)
	}
	if _, err := fb.ReadAt(make([]byte, 3), 0); !errors.Is(err, unix.EIO) {
		t.Errorf("a read through the descriptor of the replaced file = %v, want EIO", err)
	}
	if got, err := os.ReadFile(filepath.Join(share, "b.txt")); err != nil || string(got) != "new" {
		t.Errorf("b.txt on the host = %q, %v; want the new file's %q", got, err, "new")
	}
}

// refusingReleases answers the service's LockRelease ENOLCK with lock_seq
// 0, ending nothing, as a service with no room to keep it does, while on is
// set. The call goes on, naming a handle the service does not hold, so the
// reply names the service run as every reply does.
type refusingReleases struct{ on, refused atomic.Bool }

func (r *refusingReleases) intercept(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if path.Base(info.FullMethod) != "LockRelease" || !r.on.Load() {
		return handler(ctx, req)
	}
	r.refused.Store(true)
	none := proto.Clone(req.(*guestpb.HomeLockRequest)).(*guestpb.HomeLockRequest)
	none.Handle = &guestpb.HomeHandle{Id: math.MaxUint64}
	reply, err := handler(ctx, none)
	if e, ok := reply.(*guestpb.HomeErrnoReply); ok && err == nil {
		e.Errno = int32(unix.ENOLCK)
	}
	return reply, err
}

// A close whose LockRelease the service refuses ENOLCK returns, and the
// owner's lock stays held on the host until the release, sent again, is
// answered. Meanwhile the same owner's later lock call on the file, as a
// new process given the owner id would make, waits in the guest; once the
// release is answered it is sent, and it takes only what it asked.
func TestKVMRefusedCloseReleasesLater(t *testing.T) {
	refusing := &refusingReleases{}
	_, a, b := lockMountsWith(t, refusing.intercept)
	fa, fb := openRW(t, a), openRW(t, b)
	t.Cleanup(func() { refusing.on.Store(false) })
	other, err := os.OpenFile(a, os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = fcntlLock(fa, unix.F_SETLK, unix.F_WRLCK); err != nil {
		t.Fatal(err)
	}
	refusing.on.Store(true)
	closed := inThread(other.Close)
	waitDone(t, "the close whose LockRelease is refused", closed, 5*time.Second)
	if !refusing.refused.Load() {
		t.Fatal("no LockRelease was refused")
	}
	if err = fcntlLock(fb, unix.F_SETLK, unix.F_RDLCK); !errors.Is(err, unix.EAGAIN) {
		t.Errorf("a read lock in B while the release is pending = %v, want EAGAIN", err)
	}
	later := inThread(func() error { return fcntlLock(fa, unix.F_SETLK, unix.F_RDLCK) })
	notDone(t, "the owner's later lock call", later)
	refusing.on.Store(false)
	waitDone(t, "the owner's later lock call once the release was answered", later, 5*time.Second)
	if err = fcntlLock(fb, unix.F_SETLK, unix.F_RDLCK); err != nil {
		t.Errorf("a read lock in B beside A's later read lock = %v, want it taken", err)
	}
	if err = fcntlLock(fb, unix.F_SETLK, unix.F_WRLCK); !errors.Is(err, unix.EAGAIN) {
		t.Errorf("a write lock in B while A holds a read lock = %v, want EAGAIN", err)
	}
}
