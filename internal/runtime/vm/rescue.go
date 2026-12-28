package vm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

const (
	// rescueLane is no VM's key: the engine's lock of that name lets one
	// rescue run on the machine at a time.
	rescueLane = "rescue/lane"
	// rescueUnitMiB is all the memory the rescue VM's unit may hold, guest
	// and hypervisor together.
	rescueUnitMiB = 1024
	// rescueEndTimeout is what a rescue keeps of its time to remove the
	// rescue VM.
	rescueEndTimeout = time.Minute
	// checkoutsStep starts what the guest's helper reports of a boot whose
	// checkout disks did not mount, and checkoutStep, of a checkout's key,
	// target and filesystem, ext4 or xfs, each line of it for a disk the
	// guest found and whose filesystem it could not mount (guest/helper:
	// serve, mountCheckouts, mountCheckout, mountOnce).
	checkoutsStep = "mount checkouts: "
	checkoutStep  = "mount checkout %s at %s: mount %s at "
)

// What WithCheckoutRescue returns when the visit did not decide the
// outcome. None of them wraps an error of the visit.
var (
	// ErrRescueIneligible: the VM is not a stopped session VM of this
	// machine with its checkouts on disks. Nothing was tried.
	ErrRescueIneligible = errors.New("vm runtime: the VM's checkouts are not rescued")
	// ErrRescueUnproven: the VM looks stopped, but its record, its unit or
	// its disks do not prove that nothing else holds them. Nothing was
	// tried.
	ErrRescueUnproven = errors.New("vm runtime: the VM is not proven stopped with its checkout disks its own")
	// ErrRescueBusy: another rescue has the machine's one lane. Nothing
	// was tried.
	ErrRescueBusy = errors.New("vm runtime: another rescue runs")
	// ErrRescueImage: the rescue image has no base disk on this machine.
	// Nothing was tried.
	ErrRescueImage = errors.New("vm runtime: the rescue image is not on this machine")
	// ErrRescueFailed: the rescue VM did not start, did not last, ran out
	// of time or could not be removed. It says nothing of the checkouts.
	ErrRescueFailed = errors.New("vm runtime: the rescue VM failed")
)

// RescueImageError is ErrRescueImage with the image the machine lacks.
type RescueImageError struct {
	Image string
	Wake  uint64
	Err   error
}

// RescueImageMissing lets a package that does not import this one read the
// error through an interface.
func (e *RescueImageError) RescueImageMissing() (string, uint64) { return e.Image, e.Wake }

func (e *RescueImageError) Error() string { return fmt.Sprintf("%v: %v", ErrRescueImage, e.Err) }

func (e *RescueImageError) Unwrap() []error { return []error{ErrRescueImage, e.Err} }

// UnreadableCheckoutError reports checkouts that a rescue VM, booted and
// removed in full, could not serve. Wake is the stopped VM's wake count,
// which the rescue left as it was.
type UnreadableCheckoutError struct {
	Wake uint64
	// Keys are the checkouts whose disks the guest found and could not
	// mount, each one of the stopped VM's record; the VM's other checkout
	// disks mounted. With no key, every disk mounted and the checkouts on
	// them were still not read: the guest's git service refused to set them
	// up, or the rescue's time ended under the visit, which Err then says
	// with context.DeadlineExceeded.
	Keys []string
	// Err is what the guest said, or how the visit ended.
	Err error
}

// UnreadableCheckoutWake and UnreadableCheckoutKeys let a package that
// does not import this one read the error through an interface.
func (e *UnreadableCheckoutError) UnreadableCheckoutWake() uint64 { return e.Wake }

func (e *UnreadableCheckoutError) UnreadableCheckoutKeys() []string { return slices.Clone(e.Keys) }

func (e *UnreadableCheckoutError) Error() string {
	return fmt.Sprintf("vm runtime: the rescue VM cannot read the checkouts: %v", e.Err)
}

func (e *UnreadableCheckoutError) Unwrap() error { return e.Err }

// rescueKind is the rescue VM's row: its name, the one such VM a machine
// has, and its lifetime, which a rescue has from its turn to the removal
// of its VM. Tests shorten the lifetime.
var rescueKind = func() vmkind.Entry {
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

// CheckReleaseGuest probes a running guest before its final commit can
// move any branch. A guest that times out may be powered off only if
// Main has exited or is this capture's placeholder. Rescue independently
// checks that the unit has gone and that there is no saved memory.
func (r *Runtime) CheckReleaseGuest(ctx context.Context, id runtime.ID) error {
	key, ok := vmKey(id)
	if _, remote := r.onHost(id); !ok || remote {
		return nil
	}
	e := r.vms
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	rec, err := e.load(key)
	if errors.Is(err, runtime.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !rec.session() || rec.Key != key || !rec.Booted || rec.Saved || len(rec.CheckoutDisks) == 0 {
		return nil
	}
	up, err := e.running(ctx, key)
	if err != nil || !up || e.halted(ctx, key) {
		return err
	}
	h, err := e.helper(key)
	if err != nil {
		return err
	}
	probe, cancel := context.WithTimeout(ctx, helperCallTimeout)
	defer cancel()
	_, err = h.Ping(probe)
	if err == nil || probe.Err() != context.DeadlineExceeded || ctx.Err() != nil {
		return err
	}
	if !rec.Exited {
		if !rec.CaptureMain || !e.flag(e.captured, key) {
			return err
		}
		if finishErr := e.finish(ctx, rec, killedExitCode); finishErr != nil {
			return errors.Join(err, finishErr)
		}
	}
	return errors.Join(err, e.shutDown(ctx, rec, true))
}

// WithCheckoutRescue reads the checkouts of the stopped session VM id
// without starting it: a VM of its own serves copies of id's checkout
// disks while visit runs. Under the context visit gets, and only there,
// Git answers for id's run with that VM's git service, which holds every
// checkout of the run as id's disks hold it now; wake is id's wake count,
// which no start of id moves before visit returns.
//
// The rescue VM boots a new root disk over the base of image, which must
// be on this machine already, and has one CPU, an empty data disk and
// the copies, in a unit held to 1 GiB. It has nothing of the session: not
// its image, root disk, user or environment, and no network, home,
// state, cache, program or browser disk, shared folder, forwarded
// socket, setup script or process. Its guest sets up no checkout as a
// boot of id would: it takes no objects from the server and resets
// nothing. What it writes goes to the copies, which go with it, so id's
// disks stay as they were however the rescue ends; a server that stops
// mid-rescue leaves a VM that holds only copies, which systemd ends when
// the rescue's time is up and the next server start removes.
//
// One rescue runs on a machine at a time, and has the rescue kind's
// lifetime from its turn to the removal of its VM. A failed capture boot
// is recorded as exited once its unit is gone.
//
// The result is nil or the visit's own error only when the visit ran to
// its end in a rescue VM that lasted and was then removed in time.
// Otherwise it is an *UnreadableCheckoutError or a *RescueImageError,
// itself and unwrapped, or wraps one of the ErrRescue errors. It is an
// *UnreadableCheckoutError only once the rescue VM is removed.
func (r *Runtime) WithCheckoutRescue(ctx context.Context, id runtime.ID, image string, visit func(ctx context.Context, wake uint64) error) error {
	key, ok := vmKey(id)
	if !ok {
		return fmt.Errorf("%w: %s is no VM", ErrRescueIneligible, id)
	}
	if _, remote := r.onHost(id); remote {
		return fmt.Errorf("%w: VM %s is on another machine", ErrRescueIneligible, key)
	}
	return r.vms.rescue(ctx, key, image, visit)
}

func (e *engine) rescue(ctx context.Context, key, image string, visit func(context.Context, uint64) error) error {
	lane := e.keyLock(rescueLane)
	select {
	case lane <- struct{}{}:
		defer func() { <-lane }()
	default:
		return ErrRescueBusy
	}
	kind := rescueKind()
	end := time.Now().Add(kind.Lifetime)
	work, cancel := context.WithDeadline(ctx, end.Add(-rescueEndTimeout))
	defer cancel()
	// Held to the end: no start, restore, stop or removal of the source
	// passes it.
	unlock, err := e.lockCtx(work, key)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRescueFailed, err)
	}
	defer unlock()
	src, err := e.rescuable(work, key)
	if err != nil {
		return err
	}
	if err = e.endRescue(work); err != nil {
		return fmt.Errorf("%w: remove the last rescue VM: %w", ErrRescueFailed, err)
	}
	base, err := e.cfg.Images.LookupBase(image)
	if errors.Is(err, runtime.ErrNotFound) {
		return &RescueImageError{Image: image, Wake: src.WakeCount, Err: err}
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRescueFailed, err)
	}

	visited, lasted, timedOut := false, false, false
	var visitErr error
	rec, pins, err := e.newRescue(work, kind, end, image, base, src)
	if err != nil {
		err = fmt.Errorf("%w: %w", ErrRescueFailed, err)
	} else if g, bootErr := e.bootRescue(work, rec, pins, src.WakeCount); bootErr != nil {
		err = bootErr
	} else {
		bound := &rescueGit{run: key, git: g}
		bound.open.Store(true)
		// The rescue VM's end, or its guest's restart, ends the visit: a
		// guest that came up again is not the one the checkouts were set
		// up in.
		up, stop, _ := e.whileUp(work, rec.Key)
		visitErr = visit(context.WithValue(up, rescueGitKey{}, bound), src.WakeCount)
		visited, lasted = true, up.Err() == nil
		// Only the rescue's own time counts: a caller that gave up, or a
		// rescue VM that stopped first, says nothing of the checkouts.
		timedOut = errors.Is(context.Cause(up), context.DeadlineExceeded) && ctx.Err() == nil
		stop()
		bound.open.Store(false)
	}

	endCtx, endCancel := context.WithDeadline(context.WithoutCancel(ctx), end)
	defer endCancel()
	endErr := e.endRescue(endCtx)
	switch {
	case endErr != nil && visited:
		return fmt.Errorf("%w: remove the rescue VM: %w (the visit ended: %v)", ErrRescueFailed, endErr, visitErr)
	case endErr != nil:
		return fmt.Errorf("%w: remove the rescue VM: %w (before that: %v)", ErrRescueFailed, endErr, err)
	case err != nil:
		return err
	case timedOut:
		return &UnreadableCheckoutError{Wake: src.WakeCount, Err: fmt.Errorf("the rescue's time ended under the visit: %w (the visit ended: %v)", context.DeadlineExceeded, visitErr)}
	case !lasted:
		return fmt.Errorf("%w: it stopped, or the rescue's time ended, under the visit (the visit ended: %v)", ErrRescueFailed, visitErr)
	}
	return visitErr
}

// rescuable returns the record of the stopped session VM key, whose lock
// the caller holds, or why its checkouts are not rescued.
func (e *engine) rescuable(ctx context.Context, key string) (*record, error) {
	ineligible := func(why string) (*record, error) {
		return nil, fmt.Errorf("%w: VM %s %s", ErrRescueIneligible, key, why)
	}
	unproven := func(why string, err error) (*record, error) {
		if err != nil {
			return nil, fmt.Errorf("%w: VM %s: %s: %w", ErrRescueUnproven, key, why, err)
		}
		return nil, fmt.Errorf("%w: VM %s: %s", ErrRescueUnproven, key, why)
	}
	rec, err := e.load(key)
	if errors.Is(err, runtime.ErrNotFound) {
		return ineligible("is not on this machine")
	}
	if err != nil {
		return unproven("read its record", err)
	}
	if !rec.session() || len(rec.CheckoutDisks) == 0 {
		return ineligible("is not a session VM with its checkouts on disks of their own")
	}
	up, err := e.running(ctx, key)
	switch {
	case err != nil:
		return unproven("read its unit", err)
	case up:
		return ineligible("runs")
	case rec.Saved:
		return ineligible("is saved, and its memory may hold writes its disks do not")
	case rec.Key != key || rec.WakeCount == 0 || !rec.Exited && (!rec.Booted || !rec.CaptureMain):
		return unproven("its record names no stop of it", nil)
	}
	// A unit still deactivating reads as inactive while its processes hold
	// the disks.
	if _, err = os.Stat(e.cgroup(key)); err == nil {
		return unproven("its last unit still has processes", nil)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return unproven("check that its last unit stopped", err)
	}
	keys, paths := map[string]bool{}, map[string]bool{}
	for _, c := range rec.CheckoutDisks {
		if !guest.ValidCheckoutKey(c.Checkout.Key) || keys[c.Checkout.Key] || paths[c.Disk.Path] || c.Disk.Format != vmimage.FormatQcow2 {
			return unproven(fmt.Sprintf("the checkout at %s is not one disk of one checkout, as the server makes them", c.Target), nil)
		}
		if _, err = basePinOf(c.Disk.Path); err != nil {
			return unproven(fmt.Sprintf("the checkout disk at %s", c.Target), err)
		}
		keys[c.Checkout.Key], paths[c.Disk.Path] = true, true
	}
	// A failed capture boot reserves a wake before launch but cannot
	// report Main's exit. Only settle it after proving the unit is gone.
	if !rec.Exited {
		rec.Exited, rec.ExitCode, rec.ExitedAt, rec.CacheSynced = true, lostExitCode, time.Now(), false
		e.forgetHelper(key)
		if err = e.store(rec); err != nil {
			return unproven("record the failed capture boot", err)
		}
	}
	return rec, nil
}

// endRescue removes the rescue VM, when the VM of that name is one: its
// record says so, or its folder is empty, as a server that stopped before
// it wrote the record leaves it. Anything else there stays, as an error.
func (e *engine) endRescue(ctx context.Context) error {
	name := rescueKind().NamePrefix
	rec, err := e.load(name)
	switch {
	case errors.Is(err, runtime.ErrNotFound):
		if err = os.Remove(e.dir(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("vm runtime: the folder of VM %s has no record of a rescue VM: %w", name, err)
		}
		return nil
	case err != nil:
		return err
	case rec.Kind != vmkind.Rescue:
		return fmt.Errorf("vm runtime: VM %s is not a rescue VM: its record says %q", name, rec.Kind)
	}
	if err = e.destroy(ctx, name); err != nil {
		return err
	}
	// destroy leaves a rescue VM's record, so that one cut short before the
	// folder was gone is finished here by the next.
	if err = os.Remove(e.recordPath(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("vm runtime: remove VM %s: %w", name, err)
	}
	return nil
}

// newRescue makes the rescue VM for src, to end at end: its record first,
// which proves the folder a rescue VM's, then a root disk over base, a
// data disk for the git service, and a copy of each of src's checkout
// disks under the identity src's record keeps. pins are the bases beside
// src's disks, which the copies still read through.
func (e *engine) newRescue(ctx context.Context, kind vmkind.Entry, end time.Time, image string, base vmimage.Base, src *record) (_ *record, pins []string, err error) {
	name := kind.NamePrefix
	if err = os.Mkdir(e.dir(name), 0o700); err != nil {
		return nil, nil, err
	}
	rec := &record{
		Key: name, Kind: kind.Kind, Image: image, Base: base, WorkingDir: "/",
		CPUs: 1, CPULimit: 1, MemoryMiB: minMemoryMiB, NoSwap: true, Net: offline, EndsAt: end,
	}
	if err = e.store(rec); err != nil {
		return nil, nil, err
	}
	if rec.Root, err = e.cfg.Images.NewRootDisk(ctx, base, e.path(name, rootDisk)); err != nil {
		return nil, nil, fmt.Errorf("root disk: %w", err)
	}
	if rec.Data, err = e.cfg.Images.NewDataDisk(ctx, e.path(name, dataDisk), sessionDataDiskBytes, dataRootPercent); err != nil {
		return nil, nil, fmt.Errorf("data disk: %w", err)
	}
	for i, c := range src.CheckoutDisks {
		pin, pinErr := basePinOf(c.Disk.Path)
		if pinErr != nil {
			return nil, nil, fmt.Errorf("checkout disk at %s: %w", c.Target, pinErr)
		}
		pins = append(pins, pin)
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

// basePinOf is the one base beside the checkout disk at path that the
// disk reads through, by the name backingPins knows it by.
func basePinOf(path string) (string, error) {
	dir, disk := filepath.Split(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var pins []string
	for _, entry := range entries {
		if entry.Type().IsRegular() && basePin(entry.Name(), []string{disk}) {
			pins = append(pins, filepath.Join(dir, entry.Name()))
		}
	}
	if len(pins) != 1 {
		return "", fmt.Errorf("%d bases lie beside %s, and a checkout disk has one", len(pins), path)
	}
	return pins[0], nil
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
// server's record of the checkouts, and the guest starts no process. A
// guest that came up and said which checkout disks it cannot mount is an
// *UnreadableCheckoutError with wake and their keys, and one whose git
// service refused to set the mounted checkouts up is one with no key;
// every other failure is ErrRescueFailed.
func (e *engine) bootRescue(ctx context.Context, rec *record, pins []string, wake uint64) (*guest.Git, error) {
	failed := func(err error) error {
		return fmt.Errorf("%w: %w", ErrRescueFailed, err)
	}
	l, err := e.bootLaunch(ctx, rec)
	if err != nil {
		return nil, failed(err)
	}
	for _, pin := range pins {
		l.Reveal[pin] = false
	}
	if err = e.launch(ctx, rec, l); err != nil {
		return nil, failed(err)
	}
	h, err := e.helper(rec.Key)
	if err != nil {
		return nil, failed(err)
	}
	if err = e.waitHelper(ctx, rec.Key, h); err != nil {
		// A guest that is still up is asked again: only its own words tell
		// a disk it could not mount from a VM that did not come up.
		if up, upErr := e.running(ctx, rec.Key); upErr != nil || !up {
			return nil, failed(err)
		}
		pingCtx, cancel := context.WithTimeout(ctx, helperCallTimeout)
		defer cancel()
		if info, pingErr := h.Ping(pingCtx); pingErr == nil {
			if keys := unmountedCheckouts(info.BootError, rec.CheckoutDisks); len(keys) > 0 {
				return nil, &UnreadableCheckoutError{Wake: wake, Keys: keys, Err: errors.New(info.BootError)}
			}
		}
		return nil, failed(err)
	}
	g, err := e.gitClient(rec.Key)
	if err != nil {
		return nil, failed(err)
	}
	checkouts := make([]guest.Checkout, len(rec.CheckoutDisks))
	for i, c := range rec.CheckoutDisks {
		checkouts[i] = c.Checkout
	}
	setupCtx, cancel := context.WithTimeout(ctx, BootTimeout)
	defer cancel()
	if _, err = g.Setup(setupCtx, checkouts); err != nil {
		// The guest's own answer: a call that timed out or did not arrive
		// has another code.
		if status.Code(err) == codes.FailedPrecondition {
			return nil, &UnreadableCheckoutError{Wake: wake, Err: err}
		}
		return nil, failed(fmt.Errorf("set up the copies of the checkouts: %w%s", err, e.logTail(rec.Key)))
	}
	return g, nil
}

// unmountedCheckouts returns the keys of the checkouts a guest's boot
// error says it could not mount, or none when the error says anything
// else too: each of its lines must name one of disks, by key and target,
// once.
func unmountedCheckouts(bootError string, disks []checkoutDisk) []string {
	rest, ok := strings.CutPrefix(bootError, checkoutsStep)
	if !ok {
		return nil
	}
	var keys []string
	for line := range strings.SplitSeq(rest, "\n") {
		i := slices.IndexFunc(disks, func(c checkoutDisk) bool {
			return strings.HasPrefix(line, fmt.Sprintf(checkoutStep, c.Checkout.Key, c.Target, "ext4")) ||
				strings.HasPrefix(line, fmt.Sprintf(checkoutStep, c.Checkout.Key, c.Target, "xfs"))
		})
		if i < 0 || slices.Contains(keys, disks[i].Checkout.Key) {
			return nil
		}
		keys = append(keys, disks[i].Checkout.Key)
	}
	return keys
}

// dropRescue removes the rescue VM a server that stopped mid-rescue left.
func (e *engine) dropRescue(ctx context.Context) {
	lane := e.keyLock(rescueLane)
	lane <- struct{}{}
	defer func() { <-lane }()
	if err := e.endRescue(ctx); err != nil {
		slog.Warn("vm runtime: remove the rescue VM the last server left", "error", err)
	}
}
