package hostfreeze

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// opSeq numbers this process's operation files.
var opSeq atomic.Uint64

// opFile is what an operation's file holds: its kind and the boot clock
// (CLOCK_BOOTTIME, which no clock step moves) at which its own timer ends.
type opFile struct {
	Kind  string `json:"kind"`
	Until int64  `json:"until_boottime_ns"`
}

func (f *Freezer) opsDir() string { return filepath.Join(f.hostDir(), "ops") }

// Operation marks an engine operation of kind (create, boot, save,
// restore...), one that holds a VM's lock and needs its monitor to answer,
// until end is called. bound is the operation's own timer: a group freeze
// waits for the operation to end or for bound to pass, whichever is first.
// Both the lock and the operation's file are seen by the freeze service's
// freeze-group, another process, and the kernel drops their locks when the
// agent dies.
func (f *Freezer) Operation(kind string, bound time.Duration) (end func(), err error) {
	if bound <= 0 {
		return nil, fmt.Errorf("hostfreeze: operation %s needs a bound above 0", kind)
	}
	lock, err := f.lockFile()
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_SH); err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("hostfreeze: lock %s: %w", lock.Name(), err)
	}
	b, _ := json.Marshal(opFile{Kind: kind, Until: bootNow() + int64(bound)})
	path := filepath.Join(f.opsDir(), fmt.Sprintf("%d-%d.json", os.Getpid(), opSeq.Add(1)))
	file, err := f.openOpFile(path, b)
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	return func() {
		_ = os.Remove(path)
		_ = file.Close()
		_ = lock.Close()
	}, nil
}

// OperationOn is Operation for a call of the primary that came on link and
// boots a VM. It is refused unless the primary thawed the group on that
// link and the link is still up: until then no VM runs, and the first one
// would make the group anew, not frozen. The thaw is read with the
// operations' lock held, so a freeze that starts later waits for end. The
// context it returns ends at bound, as the freeze's wait does.
func (f *Freezer) OperationOn(ctx context.Context, link uint64, kind string, bound time.Duration) (context.Context, func(), error) {
	end, err := f.Operation(kind, bound)
	if err != nil {
		return nil, nil, err
	}
	f.mu.Lock()
	thawed := f.thawed && f.linked && f.link == link
	f.mu.Unlock()
	if !thawed {
		end()
		return nil, nil, errors.New("this machine's VMs are frozen: its primary has not thawed them on this link")
	}
	ctx, cancel := context.WithTimeout(ctx, bound)
	return ctx, func() {
		cancel()
		end()
	}, nil
}

// openOpFile writes an operation's file and holds its lock, which tells a
// live operation from one whose agent died. The file takes its name only
// once locked and written, so a freeze never reads one in between.
func (f *Freezer) openOpFile(path string, body []byte) (*os.File, error) {
	if err := os.MkdirAll(f.opsDir(), 0o700); err != nil {
		return nil, err
	}
	tmp := strings.TrimSuffix(path, ".json") + ".tmp"
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err == nil {
		_, err = file.Write(body)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return nil, err
	}
	return file, nil
}

func bootNow() int64 {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts); err != nil {
		return time.Now().UnixNano()
	}
	return ts.Nano()
}

// outlived says whether every live operation has passed its bound, and
// names them. Files of operations whose agent died are removed.
func (f *Freezer) outlived() ([]string, bool) {
	entries, err := os.ReadDir(f.opsDir())
	if err != nil {
		return nil, false
	}
	var kinds []string
	now := bootNow()
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(f.opsDir(), e.Name())
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		if syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			_ = os.Remove(path)
			_ = file.Close()
			continue
		}
		var op opFile
		err = json.NewDecoder(file).Decode(&op)
		_ = file.Close()
		if err != nil {
			continue
		}
		if now < op.Until {
			return nil, false
		}
		kinds = append(kinds, op.Kind+" past its bound by "+time.Duration(now-op.Until).Round(time.Millisecond).String())
	}
	return kinds, len(kinds) > 0
}

func (f *Freezer) lockFile() (*os.File, error) {
	if err := os.MkdirAll(f.hostDir(), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(f.hostDir(), "freeze.lock"), os.O_CREATE|os.O_RDWR, 0o600)
}

// exclusive takes the operations' lock alone. While an operation holds
// it, the VMs are fenced at once and, with waitOps, the wait lasts until
// every operation ended or passed its bound, ctx ends or the freeze is
// superseded; a freeze whose ctx ended writes nothing. Without the lock
// file it goes on without it.
func (f *Freezer) exclusive(ctx context.Context, by string, waitOps bool, superseded func() bool) func() {
	unlock, ok := f.tryExclusive()
	if ok {
		return unlock
	}
	f.log(map[string]any{"event": "operation-running", "by": by, "wait": waitOps})
	_ = f.fence(ctx, by)
	for waitOps && !superseded() {
		if kinds, due := f.outlived(); due {
			f.log(map[string]any{"event": "operation-outlived", "by": by, "operations": kinds})
			break
		}
		if !sleep(ctx, 50*time.Millisecond) {
			break
		}
		if unlock, ok = f.tryExclusive(); ok {
			return unlock
		}
	}
	return func() {}
}

// tryExclusive takes the operations' lock alone if no operation holds it.
// A lock file that cannot be opened stops no freeze.
func (f *Freezer) tryExclusive() (func(), bool) {
	file, err := f.lockFile()
	if err != nil {
		slog.Warn("hostfreeze: open the operations' lock; freezing without it", "error", err)
		return func() {}, true
	}
	if syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		_ = file.Close()
		return nil, false
	}
	return func() { _ = file.Close() }, true
}
