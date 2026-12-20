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

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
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
)

// budgetDisk is a filesystem whose growth counts toward the session's disk
// limit.
type budgetDisk struct {
	// path is where it is mounted, and reserve its ext4 reserved_clusters
	// file, "" for a filesystem that has none.
	path, reserve string
	checkout      bool
	seen          bool
	// firstSeen is the reserve it had when first seen, and rootReserved
	// the blocks only root may use, both in blocks.
	firstSeen, rootReserved int64
	// then is its statfs when the budget arrived.
	then unix.Statfs_t
}

// diskBudget fails the session's writes once its disks hold its limit.
// ext4 gives no writer, root included, the clusters its reserved_clusters
// file names, so raising that reserve takes free space away without a file
// the session could delete.
type diskBudget struct {
	statfs    func(string, *unix.Statfs_t) error
	readFile  func(string) ([]byte, error)
	writeFile func(string, []byte) error
	now       func() time.Time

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
		now: time.Now, disks: disks,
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
		if err != nil || unix.Stat(p.path, &st) != nil || st.Dev != number {
			continue
		}
		disks = append(disks, budgetDisk{path: p.path, reserve: filepath.Join("/sys/fs/ext4", filepath.Base(device), "reserved_clusters"), checkout: p.checkout})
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
	}
	b.log(err)
	b.budgeted = b.limit > 0 || err != nil
}

// read takes each filesystem's statfs, and the reserve of one it has not
// seen before.
func (b *diskBudget) read() ([]unix.Statfs_t, error) {
	now := make([]unix.Statfs_t, len(b.disks))
	for i := range b.disks {
		d := &b.disks[i]
		if err := b.statfs(d.path, &now[i]); err != nil {
			return nil, fmt.Errorf("statfs %s: %w", d.path, err)
		}
		if d.seen {
			continue
		}
		first, err := b.reserveOf(d.reserve)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			d.reserve = ""
		case err != nil:
			return nil, err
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
		if d.reserve == "" {
			continue
		}
		current, err := b.reserveOf(d.reserve)
		if err == nil && current != want[i] {
			err = b.writeFile(d.reserve, strconv.AppendInt(nil, want[i], 10))
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("set %s: %w", d.reserve, err))
		}
	}
	return errors.Join(errs...)
}

func (b *diskBudget) reserveOf(path string) (int64, error) {
	data, err := b.readFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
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

// reserves is the reserved_clusters value of each filesystem that keeps
// the session within limit, of which the host measured used bytes held
// when the budget arrived; each filesystem's growth since counts against
// what is left. A checkout disk takes commitRoom more. A value is never
// below the one the filesystem had when first seen, which a limit of 0
// restores, and so is that of a filesystem whose block size reads 0, as
// one mounted over a disk's path can; above that it is at most the free
// blocks, which are below the block count the kernel refuses a value at.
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
	}
	return values
}
