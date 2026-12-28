package helper

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	diskBudgetInterval = 250 * time.Millisecond
	// diskBudgetTTL is how long a budget holds that the server does not
	// renew, as it does every few seconds while it watches the session: a
	// server that stopped, or an end whose lift was lost, never leaves the
	// session's writes failing.
	diskBudgetTTL = 30 * time.Second
	// commitRoom is what a checkout disk takes past the limit, so a session
	// whose /tmp, caches or root disk reached its limit can still edit and
	// commit in its checkouts.
	commitRoom = 512 << 20
	// freedFlush is how much a filesystem must free between two ticks for
	// the loop to hand its freed blocks to the host at once (flushFreed).
	freedFlush = 16 << 20
)

// budgetDisk is a filesystem whose growth counts toward the session's disk
// limit.
type budgetDisk struct {
	// path is where it is mounted, and reserve its ext4 reserved_clusters
	// file, "" for a filesystem that has none. xfs marks an XFS filesystem,
	// whose reserve is its reserved block pool.
	path, reserve string
	xfs           bool
	checkout      bool
	seen          bool
	// lastFree is its free blocks at the last tick, and flushing is set
	// while a flushFreed of it runs.
	lastFree uint64
	flushing bool
	// firstSeen is the reserve it had when first seen, and rootReserved
	// the blocks only root may use, both in blocks.
	firstSeen, rootReserved int64
	// then is its statfs when the budget arrived.
	then unix.Statfs_t
}

// diskBudget fails the session's writes once its disks hold its limit.
// ext4 gives no writer, root included, the clusters its reserved_clusters
// file names, and XFS none of the blocks its reserved block pool holds, so
// raising that reserve takes free space away without a file the session
// could delete.
type diskBudget struct {
	statfs    func(string, *unix.Statfs_t) error
	readFile  func(string) ([]byte, error)
	writeFile func(string, []byte) error
	// pool reads XFS's reserved block pool at a path, and sets it to blocks
	// unless that is nil.
	pool  func(path string, blocks *uint64) (xfsResblks, error)
	flush func(path string) error
	now   func() time.Time

	mu    sync.Mutex
	disks []budgetDisk
	// agentRoot reports a session whose main process runs as root, and so
	// may use the blocks ext4 keeps for root.
	agentRoot bool
	// budgeted is set while a reserve may differ from its first-seen
	// value, at the time the budget of limit and used arrived.
	budgeted    bool
	at          time.Time
	limit, used int64
	// failed is the failure logged last, so one that repeats every tick is
	// logged once.
	failed string
}

func newDiskBudget(disks []budgetDisk) *diskBudget {
	return &diskBudget{
		statfs: unix.Statfs, readFile: os.ReadFile, writeFile: func(p string, data []byte) error { return os.WriteFile(p, data, 0) },
		pool: xfsPool, flush: flushFreed, now: time.Now, disks: disks,
	}
}

// budgetDisks are the root, data, cache and checkout filesystems that are
// mounted.
func budgetDisks(checkouts []guest.CheckoutMount) []budgetDisk {
	type place struct {
		serial, path string
		checkout     bool
	}
	places := []place{{"root", "/", false}, {string(guest.VolumeData), dataRoot, false}, {string(guest.VolumeCache), cacheRoot, false}}
	for _, m := range checkouts {
		places = append(places, place{m.Serial, filepath.Join(disksDir, m.Key), true})
	}
	var disks []budgetDisk
	for _, p := range places {
		device, number, err := diskBySerial(p.serial)
		var st unix.Stat_t
		var fsst unix.Statfs_t
		if err != nil || unix.Stat(p.path, &st) != nil || st.Dev != number || unix.Statfs(p.path, &fsst) != nil {
			continue
		}
		disks = append(disks, budgetDisk{
			path: p.path, reserve: filepath.Join("/sys/fs/ext4", filepath.Base(device), "reserved_clusters"),
			xfs: fsst.Type == unix.XFS_SUPER_MAGIC, checkout: p.checkout,
		})
	}
	return disks
}

func (s *service) DiskBudget(_ context.Context, req *guestpb.DiskBudgetRequest) (*guestpb.DiskBudgetReply, error) {
	if s.budget == nil {
		return nil, status.Error(codes.FailedPrecondition, "the helper is not PID 1")
	}
	if err := s.budget.set(req.GetLimitBytes(), req.GetUsedBytes()); err != nil {
		return nil, status.Errorf(codes.Internal, "set the disk budget: %v", err)
	}
	return &guestpb.DiskBudgetReply{}, nil
}

// setAgent takes the user of the session's main process, as credential
// reads it.
func (b *diskBudget) setAgent(user string) {
	uid, _, _ := strings.Cut(cmp.Or(user, "0"), ":")
	n, err := strconv.ParseUint(uid, 10, 32)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.agentRoot = err == nil && n == 0
}

// set takes a limit of which the host measured used bytes held; each
// filesystem's growth from now on counts against what is left. It fails
// when a reserve could not be set.
func (b *diskBudget) set(limit, used int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	now, err := b.read()
	if err != nil {
		return err
	}
	for i := range b.disks {
		b.disks[i].then = now[i]
	}
	b.limit, b.used, b.at = limit, used, b.now()
	err = b.apply(now)
	b.log(err)
	b.budgeted = limit > 0 || err != nil
	return err
}

func (b *diskBudget) run() {
	for range time.Tick(diskBudgetInterval) {
		b.tick()
	}
}

// tick holds the reserves to the budget, and once it is diskBudgetTTL old
// restores them.
func (b *diskBudget) tick() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.budgeted {
		return
	}
	if b.now().Sub(b.at) >= diskBudgetTTL {
		b.limit = 0
	}
	now, err := b.read()
	if err == nil {
		err = b.apply(now)
		b.startFlushes(now)
	}
	b.log(err)
	b.budgeted = b.limit > 0 || err != nil
}

// startFlushes starts a flush of each filesystem that freed freedFlush or
// more since the last tick, unless one of it runs: the host counts freed
// blocks only once their discard reaches it, and the next budget counts
// what the host measured.
func (b *diskBudget) startFlushes(now []unix.Statfs_t) {
	for i := range b.disks {
		d := &b.disks[i]
		freed := now[i].Bsize > 0 && d.lastFree > 0 && int64(now[i].Bfree)-int64(d.lastFree) >= freedFlush/now[i].Bsize
		d.lastFree = now[i].Bfree
		if !freed || d.flushing {
			continue
		}
		d.flushing = true
		path := d.path
		go func() {
			err := b.flush(path)
			b.mu.Lock()
			defer b.mu.Unlock()
			d.flushing = false
			if err != nil {
				slog.Warn("guest: hand a disk's freed blocks to the host", "path", path, "error", err)
			}
		}()
	}
}

// flushFreed has the filesystem at path discard the blocks it freed now
// rather than on its own time, by forcing its journal or log. Measured on
// loop disks mounted with discard, from when statfs shows a delete: ext4
// discards them at its next journal commit, 5 to 10 seconds later, XFS at
// its next log push, 10 to 35 seconds later; after a syncfs both have
// within a second.
func flushFreed(path string) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	return unix.Syncfs(fd)
}

// read takes each filesystem's statfs, and the reserve of one it has not
// seen before. An XFS filesystem's free blocks include those its pool
// holds, which its statfs counts as used: the session did not write them.
func (b *diskBudget) read() ([]unix.Statfs_t, error) {
	now := make([]unix.Statfs_t, len(b.disks))
	for i := range b.disks {
		d := &b.disks[i]
		if err := b.statfs(d.path, &now[i]); err != nil {
			return nil, fmt.Errorf("statfs %s: %w", d.path, err)
		}
		if d.seen && !d.xfs {
			continue
		}
		first, held, err := b.reserveOf(*d)
		switch {
		case errors.Is(err, fs.ErrNotExist) && !d.xfs:
			d.reserve = ""
		case err != nil:
			return nil, err
		case d.xfs:
			now[i].Bfree += uint64(held)
			if !d.seen {
				d.firstSeen = first
			}
		default:
			d.firstSeen, d.rootReserved = first, max(int64(now[i].Bfree-now[i].Bavail)-first, 0)
		}
		d.seen = true
	}
	return now, nil
}

// apply writes each reserve that differs from the one the budget needs. A
// mount sets the reserve back to its default, so it is read every time.
func (b *diskBudget) apply(now []unix.Statfs_t) error {
	want := reserves(b.limit, b.used, b.agentRoot, b.disks, now)
	var errs []error
	for i, d := range b.disks {
		if d.reserve == "" && !d.xfs {
			continue
		}
		current, _, err := b.reserveOf(d)
		if err == nil && current != want[i] {
			err = b.setReserve(d, want[i])
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("set the reserve of %s: %w", d.path, err))
		}
	}
	return errors.Join(errs...)
}

// reserveOf is d's reserve, in blocks, and of it what statfs counts as
// used: XFS's pool holds what it could take of what it was set to, and
// ext4's reserve holds nothing statfs counts.
func (b *diskBudget) reserveOf(d budgetDisk) (set, held int64, err error) {
	if d.xfs {
		pool, poolErr := b.pool(d.path, nil)
		return int64(pool.Resblks), int64(pool.Avail), poolErr
	}
	data, err := b.readFile(d.reserve)
	if err != nil {
		return 0, 0, err
	}
	set, err = strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	return set, 0, err
}

func (b *diskBudget) setReserve(d budgetDisk, blocks int64) error {
	if d.xfs {
		n := uint64(blocks)
		_, err := b.pool(d.path, &n)
		return err
	}
	return b.writeFile(d.reserve, strconv.AppendInt(nil, blocks, 10))
}

// xfsResblks is struct xfs_fsop_resblks of the kernel's xfs_fs.h.
type xfsResblks struct{ Resblks, Avail uint64 }

// XFS_IOC_SET_RESBLKS and XFS_IOC_GET_RESBLKS of the kernel's xfs_fs.h,
// _IOWR('X', 114) and _IOR('X', 115) of an xfsResblks, which x/sys/unix
// does not name.
const (
	xfsIocSetResblks = 0xc0105872
	xfsIocGetResblks = 0x80105873
)

// xfsPool reads the reserved block pool of the XFS filesystem at path, and
// sets it to blocks first unless that is nil.
func xfsPool(path string, blocks *uint64) (xfsResblks, error) {
	var pool xfsResblks
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return pool, err
	}
	defer func() { _ = unix.Close(fd) }()
	req := uintptr(xfsIocGetResblks)
	if blocks != nil {
		pool.Resblks, req = *blocks, xfsIocSetResblks
	}
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), req, uintptr(unsafe.Pointer(&pool))); errno != 0 {
		return pool, errno
	}
	return pool, nil
}

func (b *diskBudget) log(err error) {
	failed := ""
	if err != nil {
		failed = err.Error()
	}
	if failed != "" && failed != b.failed {
		slog.Warn("guest: keep the session's disks within its limit", "error", err)
	}
	b.failed = failed
}

// reserves is the reserve of each filesystem that keeps the session within
// limit, of which the host measured used bytes held when the budget
// arrived; each filesystem's growth since counts against what is left. A
// checkout disk takes commitRoom more. A value is never below the one the
// filesystem had when first seen, which a limit of 0 restores, and so is
// that of a filesystem whose block size reads 0, as one mounted over a
// disk's path can; above that it is at most the free blocks, which are
// below the block count the kernel refuses an ext4 value at. An XFS pool
// set above its free blocks would take blocks freed later, so a budget
// never asks one for more.
func reserves(limit, used int64, agentRoot bool, disks []budgetDisk, now []unix.Statfs_t) []int64 {
	left := limit - used
	for i, d := range disks {
		left -= (int64(d.then.Bfree) - int64(now[i].Bfree)) * now[i].Bsize
	}
	values := make([]int64, len(disks))
	for i, d := range disks {
		values[i] = d.firstSeen
		if limit == 0 || now[i].Bsize <= 0 {
			continue
		}
		room := left
		if d.checkout {
			room += commitRoom
		}
		v := int64(now[i].Bfree) - max(room, 0)/now[i].Bsize
		if !agentRoot {
			v -= d.rootReserved
		}
		values[i] = max(v, d.firstSeen)
		if d.xfs {
			values[i] = min(values[i], int64(now[i].Bfree))
		}
	}
	return values
}
