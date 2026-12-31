package vm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// Exported is a VM made on disks of its own as ExportStopped and
// CloneState read it.
type Exported struct {
	Held
	// Clean says the guest powered off with every write it made on its
	// disks. It is false for every VM that is not stopped.
	Clean bool
	// Frozen says State is a clone taken while Pause held the session's
	// processes frozen, after the guest wrote out its data.
	Frozen bool
}

// ExportStopped has visit read key's VM while its unit is down. It holds
// the VM's lock from before it reads anything until visit has returned, so
// the VM neither boots nor goes meanwhile, and it changes nothing: no mark
// is written and no removal begins. State is the VM's own state disk, open
// to read until visit returns.
//
// A key with no VM is runtime.ErrNotFound. That, a VM whose unit is up,
// one whose removal has begun, one that shares a checkout from this
// machine, one that was not made on disks of its own and a record or disk
// it cannot read are errors, before visit is asked.
func (h *Host) ExportStopped(ctx context.Context, key string, visit func(Exported) error) error {
	return h.export(ctx, key, nil, visit)
}

// ExportFinished is ExportStopped for a VM whose session's work on its
// checkout was done at wake, which its caller knows of that wake and of
// no other. A VM whose main process exited, and whose unit stays up for
// that work, is powered off first, as it is when its time to linger ends,
// with the VM's lock held from before it is read until visit has
// returned: visit reads its disks only once its unit is down, and Clean
// is what that power-off recorded.
//
// Nothing is done to a VM whose record does not store exactly wake, which
// is not zero. allow is then asked once, with the lock held, of the VM as
// it was read, with no disk open; its error leaves the VM as it is. Only
// after it is a VM that booted, exited and is not saved powered off. One
// whose main process runs is refused and left running, as is every VM
// ExportStopped refuses for another reason than a unit that is up. While
// the machine's VMs are frozen it is ErrGroupFrozen: a power-off would
// run the VM. A power-off that fails, or leaves the unit up, is an error,
// and visit is not asked.
func (h *Host) ExportFinished(ctx context.Context, key string, wake uint64, allow func(Held) error, visit func(Exported) error) error {
	if wake == 0 || allow == nil {
		return fmt.Errorf("vm runtime: VM %s: a finished export names the wake its work was done at", key)
	}
	return h.export(ctx, key, &finished{wake: wake, allow: allow}, visit)
}

// ExportQuiesced powers off a paused session after its caller has finished
// the checkout in the original guest. The caller must have an acknowledged
// Pause at this wake: Frozen alone records even a pause still in progress.
// The session never resumes. A retry reads only that shutdown's instance.
func (h *Host) ExportQuiesced(ctx context.Context, key string, wake uint64, allow func(Held) error, visit func(Exported) error) error {
	if wake == 0 || allow == nil || visit == nil {
		return errors.New("vm runtime: incomplete quiesced export")
	}
	return h.export(ctx, key, &finished{wake: wake, allow: allow, paused: true}, visit)
}

// finished is what lets an export power off a VM.
type finished struct {
	wake   uint64
	allow  func(Held) error
	paused bool
}

func (h *Host) export(ctx context.Context, key string, finish *finished, visit func(Exported) error) error {
	e := h.e
	if err := checkKey(key); err != nil {
		return err
	}
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	up, err := e.running(ctx, key)
	if err != nil {
		return err
	}
	if up && finish == nil {
		return fmt.Errorf("vm runtime: VM %s is running", key)
	}
	rec, held, err := e.held(key)
	if err != nil {
		return err
	}
	if finish != nil {
		// The disk is opened again once the guest has let go of it.
		state := held.State != nil
		if held.State != nil {
			_ = held.State.Close()
			held.State = nil
		}
		if held.Wake != finish.wake {
			return fmt.Errorf("vm runtime: VM %s is not at the wake its work was done at", key)
		}
		if finish.paused {
			live := up && rec.Frozen && !rec.Exited && !rec.CacheSynced && rec.Quiesced == ""
			retry := !up && !rec.Frozen && rec.Exited && rec.CacheSynced && rec.Quiesced == held.Instance
			if (!live && !retry) || !state || !rec.session() || !rec.Booted || !rec.SetupDone ||
				rec.Lost || rec.Saved || rec.Resumed != nil || rec.Growth != nil || rec.CaptureMain ||
				len(held.Checkouts) != 1 || held.Checkouts[0] != key || rec.CheckoutDisks[0].Disk.Path == "" || e.quarantining(key) {
				return fmt.Errorf("vm runtime: VM %s has no paused session to export", key)
			}
		}
		if err = finish.allow(held); err != nil {
			return fmt.Errorf("vm runtime: VM %s is kept as it is: %w", key, err)
		}
		if finish.paused && up {
			if err = e.powerOffQuiesced(ctx, rec, held.Instance); err != nil {
				return err
			}
			up, held.Stopped = false, true
		}
		if finish.paused {
			if err = syncDir(filepath.Dir(e.recordPath(key))); err != nil {
				return err
			}
		}
		if rec, held, err = h.powerOffExited(ctx, rec, held, up); err != nil {
			return err
		}
	}
	if held.State != nil {
		defer func() { _ = held.State.Close() }()
	}
	clean := held.Stopped && rec.CacheSynced
	if rec.Kind == vmkind.Terminal {
		clean = clean && rec.ExitCode == 0 && !rec.Lost && !rec.DraftInterrupted
	}
	return visit(Exported{Held: held, Clean: clean})
}

// Neither stop nor shutDown is suitable here: they can thaw a unit, run
// cleanup commands or force-stop a guest that never confirmed its writes.
func (e *engine) powerOffQuiesced(ctx context.Context, rec *record, instance string) error {
	key := rec.Key
	if e.groupFrozen(key) || e.frozen(key) {
		return fmt.Errorf("vm runtime: VM %s: %w", key, ErrGroupFrozen)
	}
	if e.rebooted(key) {
		return fmt.Errorf("vm runtime: VM %s is unavailable", key)
	}
	for _, m := range rec.Mounts {
		if m.Kind == runtime.MountSeed {
			return fmt.Errorf("vm runtime: VM %s needs cleanup before export", key)
		}
	}
	if err := e.flushFrozen(ctx, rec); err != nil {
		return err
	}
	h, err := e.helper(key)
	if err != nil {
		return err
	}
	check, cancel := context.WithTimeout(ctx, helperCallTimeout)
	main, err := h.Process(guest.MainID).Status(check)
	cancel()
	if err != nil {
		return err
	}
	if main.Exited || e.rebooted(key) {
		return fmt.Errorf("vm runtime: VM %s no longer holds its paused session", key)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// Once the guest accepts shutdown a lost link must not prevent us
	// from recording the outcome. Keep the caller's deadline.
	off, cancelOff := withCallerDeadline(ctx, helperCallTimeout)
	err = h.PowerOffWithState(off)
	cancelOff()
	if err != nil {
		return fmt.Errorf("vm runtime: power off VM %s: %w", key, err)
	}
	e.forgetHelper(key)
	wait, stop := withCallerDeadline(ctx, powerOffTimeout)
	defer stop()
	for {
		up, stateErr := e.running(wait, key)
		if stateErr != nil {
			return stateErr
		}
		if !up {
			break
		}
		select {
		case <-wait.Done():
			return wait.Err()
		case <-time.After(powerOffPoll):
		}
	}
	rec.Exited, rec.ExitCode, rec.ExitedAt = true, killedExitCode, time.Now()
	rec.Frozen, rec.CacheSynced = false, true
	if err = errors.Join(e.dropSnapshots(key, true), e.releasePrograms(rec)); err != nil {
		return err
	}
	e.retireCache(rec)
	rec.Quiesced = instance
	return e.store(rec)
}

// powerOffExited powers off the VM read as rec and was where its unit is
// up, with the VM's lock held by its caller, and reads it again with its
// unit down: it is the VM that was read, at the wake it had.
func (h *Host) powerOffExited(ctx context.Context, rec *record, was Held, up bool) (*record, Held, error) {
	e, key := h.e, rec.Key
	if up {
		switch {
		case !was.Booted || !was.Stopped || was.Wake == 0:
			return nil, Held{}, fmt.Errorf("vm runtime: VM %s has not exited at a stored wake", key)
		case h.e.groupFrozen(key):
			return nil, Held{}, fmt.Errorf("vm runtime: VM %s: %w", key, ErrGroupFrozen)
		}
		if err := e.shutDown(ctx, rec, true); err != nil {
			return nil, Held{}, fmt.Errorf("vm runtime: power off VM %s: %w", key, err)
		}
		still, err := e.running(ctx, key)
		if err != nil {
			return nil, Held{}, err
		}
		if still {
			return nil, Held{}, fmt.Errorf("vm runtime: VM %s is still running after its power-off", key)
		}
	}
	rec, now, err := e.held(key)
	if err != nil {
		return nil, Held{}, err
	}
	if now.Instance != was.Instance || now.Wake != was.Wake || now.Stopped != was.Stopped {
		if now.State != nil {
			_ = now.State.Close()
		}
		return nil, Held{}, fmt.Errorf("vm runtime: VM %s is not the one that was read", key)
	}
	return rec, now, nil
}

// CloneState is an atomic reflink of the state disk of key's running VM,
// taken with the VM's lock held. The lock is not held once CloneState has
// returned: State is the clone, which has no name, never changes, and is
// the caller's to close. A clone can require journal recovery, so it is
// never Clean.
//
// With frozen false the guest is asked to write out its data first, and a
// guest that does not answer is cloned as it is. With frozen true the
// clone is of a session Pause froze, at the wake FrozenWake answers: its
// guest must have written out its data with the session's processes
// frozen, so nothing of the session writes the disk after the clone, and
// the answer says Frozen. A VM whose unit is frozen answers no guest, and
// is refused then.
//
// A VM that ExportStopped refuses for another reason than a unit that is
// up, one whose unit is down, one with no state disk and one with no
// stored wake are errors.
func (h *Host) CloneState(ctx context.Context, key string, frozen bool) (Exported, error) {
	e := h.e
	if err := checkKey(key); err != nil {
		return Exported{}, err
	}
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		return Exported{}, err
	}
	defer unlock()
	if _, err = e.requireRunning(ctx, key, "clone the state disk of"); err != nil {
		return Exported{}, err
	}
	rec, held, err := e.held(key)
	if err != nil {
		return Exported{}, err
	}
	disk := held.State
	if disk == nil || held.Wake == 0 {
		err = fmt.Errorf("vm runtime: VM %s has no state disk at a stored wake", key)
	} else if rec.Kind == vmkind.Terminal && !frozen {
		err = errors.New("vm runtime: a draft checkpoint requires a paused terminal")
	} else if frozen {
		err = e.flushFrozen(ctx, rec)
	} else {
		e.syncState(ctx, rec)
		err = ctx.Err()
	}
	if err == nil {
		held.State, err = reflinkState(disk)
	}
	if disk != nil {
		_ = disk.Close()
	}
	if err != nil {
		return Exported{}, err
	}
	return Exported{Held: held, Frozen: frozen}, nil
}

// flushFrozen has the guest of rec's VM write out its data to its disks,
// and fails unless Pause froze the VM's session and its guest answered.
func (e *engine) flushFrozen(ctx context.Context, rec *record) error {
	if !rec.Frozen || rec.Saved || e.frozen(rec.Key) {
		return fmt.Errorf("vm runtime: VM %s: the session is not frozen with a guest that answers", rec.Key)
	}
	h, err := e.helper(rec.Key)
	if err == nil && rec.Kind == vmkind.Terminal {
		// Pause records Frozen before the request. After an interrupted
		// pause the guest must still confirm the freeze before capture.
		freezeCtx, cancel := context.WithTimeout(ctx, sessionFreezeTimeout)
		err = h.FreezeSession(freezeCtx, true)
		cancel()
	}
	if err == nil {
		flushCtx, cancel := context.WithTimeout(ctx, syncTimeout)
		err = h.Flush(flushCtx)
		cancel()
	}
	if err != nil {
		return fmt.Errorf("vm runtime: VM %s: write the frozen session's data to its disk: %w", rec.Key, err)
	}
	return nil
}

// reflinkState is a reflink of disk in a file with no name, beside it.
func reflinkState(disk *os.File) (*os.File, error) {
	clone, err := os.CreateTemp(filepath.Dir(disk.Name()), ".point-*")
	if err != nil {
		return nil, err
	}
	if err = os.Remove(clone.Name()); err == nil {
		err = unix.IoctlFileClone(int(clone.Fd()), int(disk.Fd()))
	}
	if err != nil {
		_ = clone.Close()
		return nil, fmt.Errorf("vm runtime: clone state disk: %w", err)
	}
	return clone, nil
}

// held reads key's VM as Release reads it before it asks decide, with the
// VM's lock held by its caller, who closes State.
func (e *engine) held(key string) (*record, Held, error) {
	if _, err := os.Stat(e.dir(key)); errors.Is(err, fs.ErrNotExist) {
		return nil, Held{}, fmt.Errorf("vm runtime: VM %q: %w", key, runtime.ErrNotFound)
	} else if err != nil {
		return nil, Held{}, fmt.Errorf("vm runtime: VM %s: %w", key, err)
	}
	if _, err := os.Lstat(e.path(key, releaseFile)); err == nil {
		return nil, Held{}, fmt.Errorf("%w: VM %s", ErrReleaseBegun, key)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, Held{}, fmt.Errorf("vm runtime: VM %s: %w", key, err)
	}
	raw, err := os.ReadFile(e.recordPath(key))
	if err != nil {
		return nil, Held{}, fmt.Errorf("vm runtime: read VM %q: %w", key, err)
	}
	rec, err := decodeRecord(key, raw)
	if err != nil {
		return nil, Held{}, err
	}
	// decodeRecord gives a booted VM with no stored count a count of 1.
	var stored struct {
		WakeCount uint64 `json:"wake_count"`
	}
	if err = json.Unmarshal(raw, &stored); err != nil {
		return nil, Held{}, fmt.Errorf("vm runtime: decode VM %q: %w", key, err)
	}
	switch {
	case len(rec.Checkouts) > 0:
		return nil, Held{}, fmt.Errorf("vm runtime: VM %s shares a checkout from this machine", key)
	case rec.Instance == "":
		return nil, Held{}, fmt.Errorf("vm runtime: VM %s was not made on disks of its own", key)
	}
	held := Held{Booted: rec.Booted, Stopped: rec.Exited && !rec.Saved, Wake: stored.WakeCount}
	outside := []string{rec.State.Path}
	for _, c := range rec.CheckoutDisks {
		held.Checkouts = append(held.Checkouts, c.Checkout.Key)
		outside = append(outside, c.Disk.Path)
	}
	if held.Instance, err = instanceOf(rec.Instance, outside); err != nil {
		return nil, Held{}, fmt.Errorf("vm runtime: VM %s: %w", key, err)
	}
	if rec.State.Path == "" {
		return rec, held, nil
	}
	info, err := os.Lstat(rec.State.Path)
	if err != nil {
		return nil, Held{}, fmt.Errorf("vm runtime: VM %s: state disk: %w", key, err)
	}
	if !info.Mode().IsRegular() {
		return nil, Held{}, fmt.Errorf("vm runtime: VM %s: state disk is not a regular file", key)
	}
	if held.State, err = os.OpenFile(rec.State.Path, os.O_RDONLY|unix.O_NOFOLLOW, 0); err != nil {
		return nil, Held{}, fmt.Errorf("vm runtime: VM %s: state disk: %w", key, err)
	}
	return rec, held, nil
}
