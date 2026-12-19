package vm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/vmkind"
)

const (
	// rescueLane is no VM's key: the engine's lock of that name lets one
	// rescue run on the machine at a time.
	rescueLane = "rescue/lane"
	// rescueMemoryMiB is the rescue VM's memory limit, as a session states
	// its own.
	rescueMemoryMiB = 1024
	// rescueEndTimeout bounds the removal of the rescue VM once a rescue
	// ends, whatever ended it.
	rescueEndTimeout = time.Minute
)

// rescueKind is the rescue VM's row: its name, the one such VM a machine
// has, and its lifetime, which systemd holds it to when no server does.
func rescueKind() vmkind.Entry {
	k, _ := vmkind.Of(vmkind.Rescue)
	return k
}

type rescueGitKey struct{}

// rescueGit is the rescue VM's git service for the checkouts of run, for
// as long as the rescue's visit runs.
type rescueGit struct {
	run  string
	git  *guest.Git
	open atomic.Bool
}

// rescuedGit returns the git service a rescue of run bound to ctx.
func rescuedGit(ctx context.Context, run string) (*guest.Git, bool) {
	b, _ := ctx.Value(rescueGitKey{}).(*rescueGit)
	if b == nil || b.run != run || !b.open.Load() {
		return nil, false
	}
	return b.git, true
}

// WithCheckoutRescue reads the checkouts of the stopped session VM id
// without starting it: a VM of its own serves copies of id's checkout
// disks while visit runs. Under the context visit gets, and only there,
// Git answers for id's run with that VM's git service, which holds every
// checkout of the run as id's disks hold it now; wake is id's wake count,
// which no start of id moves before visit returns.
//
// The rescue VM boots a new root disk over the base of id's image and has
// one CPU, 1 GiB, an empty data disk and the copies, and nothing else of
// the session: no network, home, state, cache, program or browser disk,
// no shared folder, forwarded socket, environment, setup script or
// process. Its guest sets up no checkout as a boot of id would: it takes
// no objects from the server and resets nothing. What it writes goes to
// the copies, which go with it, so id's disks stay as they were whether
// the rescue succeeds, fails or is cut short; a server that stops
// mid-rescue leaves a VM that holds only copies, which systemd ends at
// its lifetime and the next server start removes.
//
// One rescue runs on a machine at a time, and from its turn on has the
// rescue VM's lifetime, its start included. A VM that runs, is saved, has
// no recorded stop, or whose last unit still has processes is refused as
// it is: nothing of id is stopped, changed or removed.
func (r *Runtime) WithCheckoutRescue(ctx context.Context, id runtime.ID, visit func(ctx context.Context, wake uint64) error) error {
	key, ok := vmKey(id)
	if !ok {
		return fmt.Errorf("vm runtime: only a session VM's checkouts are rescued, not %s", id)
	}
	if v, remote := r.onHost(id); remote {
		return v.notHere("rescue the checkouts of")
	}
	return r.vms.rescue(ctx, key, visit)
}

func (e *engine) rescue(ctx context.Context, key string, visit func(context.Context, uint64) error) (err error) {
	lane := e.keyLock(rescueLane)
	select {
	case lane <- struct{}{}:
		defer func() { <-lane }()
	case <-ctx.Done():
		return fmt.Errorf("vm runtime: wait for the rescue that runs now: %w", ctx.Err())
	}
	kind := rescueKind()
	ctx, cancel := context.WithTimeout(ctx, kind.Lifetime)
	defer cancel()
	// Held to the end: no start, restore, stop or removal of the source
	// passes it.
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	src, err := e.rescuable(ctx, key)
	if err != nil {
		return err
	}
	name := kind.NamePrefix
	if err = e.destroy(ctx, name); err != nil {
		return fmt.Errorf("vm runtime: remove the last rescue VM: %w", err)
	}
	defer func() {
		endCtx, endCancel := context.WithTimeout(context.WithoutCancel(ctx), rescueEndTimeout)
		defer endCancel()
		if endErr := e.destroy(endCtx, name); endErr != nil {
			err = errors.Join(err, fmt.Errorf("vm runtime: remove the rescue VM: %w", endErr))
		}
	}()
	rec, pins, err := e.newRescue(ctx, kind, src)
	if err != nil {
		return fmt.Errorf("vm runtime: rescue the checkouts of VM %s: %w", key, err)
	}
	g, err := e.bootRescue(ctx, rec, pins)
	if err != nil {
		return fmt.Errorf("vm runtime: rescue the checkouts of VM %s: %w", key, err)
	}
	bound := &rescueGit{run: key, git: g}
	bound.open.Store(true)
	defer bound.open.Store(false)
	// The rescue VM's end, or its guest's restart, ends the visit: a guest
	// that came up again is not the one the checkouts were set up in.
	upCtx, stop, _ := e.whileUp(ctx, name)
	defer stop()
	return visit(context.WithValue(upCtx, rescueGitKey{}, bound), src.WakeCount)
}

// rescuable returns the record of the stopped session VM key, whose lock
// the caller holds, or why its checkouts are not rescued.
func (e *engine) rescuable(ctx context.Context, key string) (*record, error) {
	rec, err := e.load(key)
	if err != nil {
		return nil, err
	}
	refused := func(why string) (*record, error) {
		return nil, fmt.Errorf("vm runtime: the checkouts of VM %s are not rescued: %s", key, why)
	}
	if !rec.session() || len(rec.CheckoutDisks) == 0 {
		return refused("it is not a session VM with its checkouts on disks of their own")
	}
	up, err := e.running(ctx, key)
	if err != nil {
		return nil, err
	}
	switch {
	case up:
		return refused("it runs")
	case rec.Saved:
		return refused("it is saved, and its memory may hold writes its disks do not")
	case !rec.Exited || rec.WakeCount == 0:
		return refused("it has no recorded stop")
	}
	// A unit still deactivating reads as inactive while its processes hold
	// the disks.
	if _, err = os.Stat(e.cgroup(key)); err == nil {
		return refused("its last unit still has processes")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("vm runtime: check that the last unit of VM %s stopped: %w", key, err)
	}
	return rec, nil
}

// newRescue makes the rescue VM for src: its folder, a root disk over
// src's base, a data disk for the git service, and a copy of each of
// src's checkout disks under the identity src's record keeps. pins are
// the bases beside src's disks, which the copies still read through.
func (e *engine) newRescue(ctx context.Context, kind vmkind.Entry, src *record) (_ *record, pins []string, err error) {
	name := kind.NamePrefix
	if err = os.MkdirAll(e.dir(name), 0o700); err != nil {
		return nil, nil, err
	}
	rec := &record{
		Key: name, Kind: kind.Kind, Image: src.Image, Base: src.Base, WorkingDir: "/",
		CPUs: 1, CPULimit: 1, MemoryMiB: rescueMemoryMiB, NoSwap: true, Net: offline, Lifetime: kind.Lifetime,
	}
	if rec.Root, err = e.cfg.Images.NewRootDisk(ctx, src.Base, e.path(name, rootDisk)); err != nil {
		return nil, nil, fmt.Errorf("root disk: %w", err)
	}
	if rec.Data, err = e.cfg.Images.NewDataDisk(ctx, e.path(name, dataDisk), sessionDataDiskBytes, dataRootPercent); err != nil {
		return nil, nil, fmt.Errorf("data disk: %w", err)
	}
	for i, c := range src.CheckoutDisks {
		found, pinErr := basePins(c.Disk.Path)
		if pinErr != nil {
			return nil, nil, fmt.Errorf("checkout disk at %s: %w", c.Target, pinErr)
		}
		pins = append(pins, found...)
		disk := c.Disk
		disk.Path = e.path(name, checkoutSerial(i)+".img")
		if err = cloneDisk(c.Disk.Path, disk.Path); err != nil {
			return nil, nil, fmt.Errorf("copy the checkout disk at %s: %w", c.Target, err)
		}
		// A head is what a first boot checks out, and the copy is of a
		// checkout as its session left it.
		checkout := c.Checkout
		checkout.Head = ""
		rec.CheckoutDisks = append(rec.CheckoutDisks, checkoutDisk{Target: c.Target, Disk: disk, Checkout: checkout})
	}
	return rec, pins, e.store(rec)
}

// basePins are the bases beside the checkout disk at path that the disk
// may read through, by the names backingPins knows them by.
func basePins(path string) ([]string, error) {
	dir, disk := filepath.Split(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var pins []string
	for _, entry := range entries {
		if entry.Type().IsRegular() && basePin(entry.Name(), []string{disk}) {
			pins = append(pins, filepath.Join(dir, entry.Name()))
		}
	}
	return pins, nil
}

// cloneDisk makes dst, which must not exist, share every block of the
// disk at src, which is only read: a write to either stays its own. Tests
// replace it where their filesystem clones no file.
var cloneDisk = func(src, dst string) (err error) {
	from, err := os.OpenFile(src, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() { _ = from.Close() }()
	info, err := from.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", src)
	}
	to, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, to.Close()) }()
	if err = unix.IoctlFileClone(int(to.Fd()), int(from.Fd())); err != nil {
		return fmt.Errorf("clone %s: %w", src, err)
	}
	return nil
}

// bootRescue starts rec's VM and returns its git service once it serves
// rec's checkouts. It is no boot of a session: nothing is asked of the
// server's record of the checkouts, and the guest starts no process.
func (e *engine) bootRescue(ctx context.Context, rec *record, pins []string) (*guest.Git, error) {
	l, err := e.bootLaunch(ctx, rec)
	if err != nil {
		return nil, err
	}
	for _, pin := range pins {
		l.Reveal[pin] = false
	}
	if err = e.launch(ctx, rec, l); err != nil {
		return nil, err
	}
	h, err := e.helper(rec.Key)
	if err != nil {
		return nil, err
	}
	if err = e.waitHelper(ctx, rec.Key, h); err != nil {
		return nil, err
	}
	g, err := e.gitClient(rec.Key)
	if err != nil {
		return nil, err
	}
	checkouts := make([]guest.Checkout, len(rec.CheckoutDisks))
	for i, c := range rec.CheckoutDisks {
		checkouts[i] = c.Checkout
	}
	setupCtx, cancel := context.WithTimeout(ctx, BootTimeout)
	defer cancel()
	if _, err = g.Setup(setupCtx, checkouts); err != nil {
		return nil, fmt.Errorf("set up the copies of the checkouts: %w%s", err, e.logTail(rec.Key))
	}
	return g, nil
}

// dropRescue removes the rescue VM a server that stopped mid-rescue left.
func (e *engine) dropRescue(ctx context.Context) {
	free := e.lock(rescueLane)
	defer free()
	if err := e.destroy(ctx, rescueKind().NamePrefix); err != nil {
		slog.Warn("vm runtime: remove the rescue VM the last server left", "error", err)
	}
}
