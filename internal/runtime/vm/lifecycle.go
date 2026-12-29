package vm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

const (
	defaultStopGrace = 10 * time.Second
	killGrace        = 5 * time.Second
	// endTimeout bounds the wait for systemd to see a killed unit gone.
	endTimeout      = 10 * time.Second
	powerOffTimeout = 15 * time.Second
	// helperCallTimeout bounds one short call to the helper, whose client
	// otherwise waits for a guest that may never answer again.
	helperCallTimeout = 5 * time.Second
	// sessionFreezeTimeout bounds freezing a session, which waits for every
	// task to leave its killable waits.
	sessionFreezeTimeout = 10 * time.Second
	// lostExitCode reports a VM that ended without its helper reporting
	// Main's exit: the host killed it, the guest crashed or the host
	// rebooted.
	lostExitCode = 255
	// killedExitCode is 128+SIGKILL, what a container reports after a stop
	// had to kill.
	killedExitCode = 137
	waitPoll       = 200 * time.Millisecond
	// powerOffPoll is short: a guest told to power off is gone about 0.2 s
	// later, and the stop, destroy or restart waiting for it holds the VM's
	// lock.
	powerOffPoll = 25 * time.Millisecond
	// lingerTimeout bounds how long a VM stays up after its main process
	// exited: long enough for the server to finish the session's checkout,
	// which is on the VM's disk.
	lingerTimeout = 10 * time.Minute
	// lingerPoll is how often a linger looks whether the VM is frozen.
	lingerPoll = 30 * time.Second
)

func (e *engine) running(ctx context.Context, key string) (bool, error) {
	st, err := e.units.State(ctx, unitName(key))
	return st.Active, err
}

func (e *engine) requireRunning(ctx context.Context, key, action string) (*record, error) {
	rec, err := e.load(key)
	if err != nil {
		return nil, err
	}
	up, err := e.running(ctx, key)
	if err != nil {
		return nil, err
	}
	if !up || rec.Exited {
		return nil, fmt.Errorf("vm runtime: %s VM %s: it is not running", action, key)
	}
	return rec, nil
}

// stop ends Main as docker stop ends a container's main process, and a
// saved VM's saved state with it, as the memory file a woken guest was
// mapped from goes once its monitor has ended. Every helper call is
// bounded, so a guest that stopped answering is killed instead of holding
// the VM's lock; a wait for that lock ends with ctx.
func (e *engine) stop(ctx context.Context, key string, grace time.Duration) error {
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	rec, err := e.load(key)
	if err != nil {
		return err
	}
	up, err := e.running(ctx, key)
	if err != nil {
		return err
	}
	if up && rec.Exited {
		return nil
	}
	if !up {
		if err = e.dropSnapshots(key, true); err != nil || !rec.Saved {
			return err
		}
		rec.Saved, rec.Resumed = false, nil
		if err = e.store(rec); err != nil {
			return err
		}
		e.retireCache(rec)
		return errors.Join(e.releasePrograms(rec), e.store(rec))
	}
	return e.stopRunning(ctx, key, rec, grace)
}

func (e *engine) stopRunning(ctx context.Context, key string, rec *record, grace time.Duration) error {
	var err error
	// Up, a saved VM is a guest a wake resumed, which runs past its saved
	// state and is mapped from its memory file until it is down.
	if rec.Saved {
		rec.Saved, rec.Resumed = false, nil
		if err = e.store(rec); err != nil {
			return err
		}
	}
	_ = e.thaw(key)
	api := newCHAPI(e.path(key, apiSocket))
	if state, stateErr := api.state(ctx); stateErr == nil && state == "Paused" {
		if err = e.resumeGuest(ctx, rec); err != nil {
			return fmt.Errorf("vm runtime: resume before stop: %w", err)
		}
	}
	if rec.Frozen {
		// SIGKILL reaches a frozen session too, so a thaw that fails costs
		// only the grace period.
		_ = e.thawSession(ctx, rec)
	}
	if grace < 0 {
		grace = defaultStopGrace
	}
	h, err := e.helper(key)
	if err != nil {
		return err
	}
	code, ended := endMain(ctx, h.Process(guest.MainID), grace)
	if err = e.finish(ctx, rec, code); err != nil || ended || len(rec.CheckoutDisks) == 0 {
		return err
	}
	// A guest that never confirmed Main's end serves no git work either.
	return e.shutDown(ctx, rec, true)
}

// signal has the helper, which runs as root, signal Main: an exec runs as
// the session user, who may not signal the helper.
func (e *engine) signal(ctx context.Context, key string, sig syscall.Signal) error {
	if _, err := e.requireRunning(ctx, key, "signal"); err != nil {
		return err
	}
	h, err := e.helper(key)
	if err != nil {
		return err
	}
	if err = h.Process(guest.MainID).Signal(ctx, sig); err != nil {
		return fmt.Errorf("vm runtime: signal the main process of VM %s: %w", key, err)
	}
	return nil
}

// endMain ends Main and reports its exit code, and whether the helper
// confirmed that it ended.
func endMain(ctx context.Context, main process, grace time.Duration) (int, bool) {
	signal := func(sig syscall.Signal) error {
		sigCtx, cancel := context.WithTimeout(ctx, helperCallTimeout)
		defer cancel()
		return main.Signal(sigCtx, sig)
	}
	waitFor := func(d time.Duration) (int, bool) {
		waitCtx, cancel := context.WithTimeout(ctx, d)
		defer cancel()
		code, err := main.Wait(waitCtx)
		return code, err == nil
	}
	err := signal(syscall.SIGTERM)
	if errors.Is(err, guest.ErrNotFound) {
		return 0, true
	}
	if err != nil {
		return killedExitCode, false
	}
	if code, ok := waitFor(grace); ok {
		return code, true
	}
	if signal(syscall.SIGKILL) == nil {
		if code, ok := waitFor(killGrace); ok {
			return code, true
		}
	}
	return killedExitCode, false
}

// finish records Main's exit and powers the VM off; it holds the key's
// lock. A VM with checkouts on its disks lingers instead, with only the
// helper and its git service up, which the server still needs for the
// session's checkout, until Destroy, a new Start or lingerTimeout: the
// helper ends every session process when Main exits.
func (e *engine) finish(ctx context.Context, rec *record, code int) error {
	rec.Exited, rec.ExitCode, rec.ExitedAt = true, code, time.Now()
	if err := e.store(rec); err != nil {
		return err
	}
	if len(rec.CheckoutDisks) == 0 {
		return e.shutDown(ctx, rec, true)
	}
	e.endLinger(rec.Key, rec.Boots, lingerTimeout)
	return nil
}

// shutDown powers the VM off, lets go of its program disks, of the memory
// file a woken guest was mapped from and, when retire is set, of its cache
// disk, which becomes its pool's newest cache if the VM went down clean.
func (e *engine) shutDown(ctx context.Context, rec *record, retire bool) error {
	clean, err := e.powerOff(ctx, rec)
	if err != nil {
		return err
	}
	rec.CacheSynced = clean
	if err = errors.Join(e.dropSnapshots(rec.Key, true), e.releasePrograms(rec), e.store(rec)); err != nil {
		return err
	}
	if retire {
		e.retireCache(rec)
	}
	return nil
}

// powerOffExited powers key's VM off if it lingers with its main process
// exited.
func (e *engine) powerOffExited(ctx context.Context, key string) error {
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	rec, err := e.load(key)
	if err != nil {
		return err
	}
	up, err := e.running(ctx, key)
	if err != nil || !up || !rec.Exited {
		return err
	}
	return e.shutDown(ctx, rec, true)
}

// endLinger powers the VM off after d unless a new boot started or it went
// down clean before: a power-off of a VM that is down reports it as not
// clean, and what was stored of its disks says it was. While the slice of
// the VM is frozen its server is out of reach, and the guest could write
// nothing: the linger begins again once it is thawed.
func (e *engine) endLinger(key string, boot int, d time.Duration) {
	step := min(d, lingerPoll)
	time.AfterFunc(step, func() {
		unlock := e.lock(key)
		defer unlock()
		rec, err := e.load(key)
		if err != nil || !rec.Exited || rec.Boots != boot || rec.CacheSynced {
			return
		}
		if e.groupFrozen(key) {
			d, step = lingerTimeout, 0
		}
		if d > step {
			e.endLinger(key, boot, d-step)
			return
		}
		if err = e.shutDown(context.Background(), rec, true); err != nil {
			slog.Warn("vm runtime: power off a VM whose session ended", "vm", key, "error", err)
		}
	})
}

// settle schedules the end of every VM that was lingering when the server
// stopped, removes the cache disk an earlier server left with a stopped
// one, and lowers the CPU weight of a VM whose start that server never
// ended. It promotes none: a server start must not copy every such disk at
// once, nor put one that stopped long ago over its pool's newest cache.
func (e *engine) settle(ctx context.Context) {
	keys, err := e.keys()
	if err != nil {
		slog.Warn("vm runtime: list VMs", "error", err)
		return
	}
	for _, key := range keys {
		e.lowerLeftCPUWeight(key)
		e.settleVM(ctx, key)
	}
}

func (e *engine) settleVM(ctx context.Context, key string) {
	unlock := e.lock(key)
	defer unlock()
	rec, err := e.load(key)
	if err != nil || !rec.Exited || rec.Saved {
		return
	}
	switch up, err := e.running(ctx, key); {
	case err != nil:
	case up:
		e.endLinger(key, rec.Boots, max(0, lingerTimeout-time.Since(rec.ExitedAt)))
	default:
		e.dropCache(rec)
	}
}

// powerOff reports a VM that powered itself off, which flushes its disks,
// as clean; one the unit's stop had to kill is not. The caller's ctx
// cancelling it does not cut it short; its deadline does, unitStopTimeout
// bounding the unit's stop when it has none.
func (e *engine) powerOff(ctx context.Context, rec *record) (bool, error) {
	caller := ctx
	stop := func() error {
		stopCtx, cancel := withCallerDeadline(caller, unitStopTimeout)
		defer cancel()
		return e.units.Stop(stopCtx, unitName(rec.Key))
	}
	ctx, cancel := withCallerDeadline(caller, powerOffTimeout)
	defer cancel()
	_ = e.thaw(rec.Key)
	e.removeSeeds(ctx, rec)
	h, err := e.helper(rec.Key)
	if err == nil {
		offCtx, offCancel := context.WithTimeout(ctx, helperCallTimeout)
		if rec.Cache.Path != "" {
			rec.CacheUse = e.cacheUse(offCtx, rec.Key)
		}
		err = h.PowerOff(offCtx)
		offCancel()
	}
	e.forgetHelper(rec.Key)
	if err != nil {
		return false, stop()
	}
	for {
		up, err := e.running(ctx, rec.Key)
		if err == nil && !up {
			return true, nil
		}
		select {
		case <-ctx.Done():
			return false, stop()
		case <-time.After(powerOffPoll):
		}
	}
}

// removeSeeds removes the copies of the home's logins a boot made on the
// session's state disk, which outlives the VM; the next boot copies them
// again. It runs as the session's user: as root, a symlink the session put
// in a login's path would have root remove a file of that name elsewhere.
func (e *engine) removeSeeds(ctx context.Context, rec *record) {
	argv := []string{"rm", "-f", "--"}
	for _, m := range rec.Mounts {
		if m.Kind == runtime.MountSeed {
			argv = append(argv, m.ContainerPath)
		}
	}
	if len(argv) == 3 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, helperCallTimeout)
	defer cancel()
	h, err := e.helper(rec.Key)
	code, out := 0, ""
	if err == nil {
		code, out, err = e.runAs(ctx, h, rec, rec.User, argv)
	}
	if err != nil || code != 0 {
		slog.Warn("vm runtime: the session's disk keeps its copies of the home's logins until its next boot", "vm", rec.Key, "exit", code, "output", strings.TrimSpace(out), "error", err)
	}
}

// syncState writes the guest's unwritten data to the session's state disk
// before its vCPUs stop: a destroy cannot sync a paused guest, and the disk
// outlives the VM. The guest keeps its page cache, which its wake carries
// on with.
func (e *engine) syncState(ctx context.Context, rec *record) {
	if rec.State.Path == "" || e.frozen(rec.Key) {
		return
	}
	h, err := e.helper(rec.Key)
	if err == nil {
		flushCtx, cancel := context.WithTimeout(ctx, syncTimeout)
		err = h.Flush(flushCtx)
		cancel()
	}
	if err != nil {
		slog.Warn("vm runtime: write the guest's data to the session's disk before its vCPUs stop", "vm", rec.Key, "error", err)
	}
}

// withCallerDeadline is a context that ctx cancelling does not end, which
// ends after d or at ctx's deadline, whichever is first.
func withCallerDeadline(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	deadline := time.Now().Add(d)
	if at, ok := ctx.Deadline(); ok && at.Before(deadline) {
		deadline = at
	}
	return context.WithDeadline(context.WithoutCancel(ctx), deadline)
}

// kill thaws first, as stop, powerOff and destroy do: a frozen unit handles
// no SIGTERM, and would hold the stop for its whole TimeoutStopSec.
func (e *engine) kill(ctx context.Context, key string) {
	e.forgetHelper(key)
	_ = e.thaw(key)
	_ = e.units.Stop(ctx, unitName(key))
}

// end kills every process of key's unit by its cgroup.kill, which works in
// a frozen unit and a frozen slice: systemctl stop sends a SIGTERM no frozen
// process handles and waits out the unit's stop timeout, and a graceful stop
// first runs the guest again. A VM with no unit, or no record, is only
// waited for.
func (e *engine) end(ctx context.Context, key string) error {
	if err := checkKey(key); err != nil {
		return err
	}
	// The lock may be held by a boot stuck in its guest, which only the
	// kill ends. That call may start the unit again while the first kill
	// waits, so it is the kill under the lock that answers.
	_ = e.cut(ctx, key)
	unlock := e.lock(key)
	defer unlock()
	e.forgetHelper(key)
	if err := e.cut(ctx, key); err != nil {
		return err
	}
	rec, err := e.load(key)
	if errors.Is(err, runtime.ErrNotFound) {
		return nil
	}
	if err != nil || rec.Exited || !rec.Booted {
		return err
	}
	rec.Exited, rec.ExitCode, rec.ExitedAt, rec.CacheSynced = true, killedExitCode, time.Now(), false
	return errors.Join(e.releasePrograms(rec), e.store(rec))
}

// cut kills every process of key's unit and waits until systemd has seen
// the unit go.
func (e *engine) cut(ctx context.Context, key string) error {
	cgroup := e.cgroup(key)
	if err := writeCgroup(filepath.Join(cgroup, "cgroup.kill"), "1"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("vm runtime: end VM %s: %w", key, err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, endTimeout)
	defer cancel()
	for {
		// A deactivating unit reads as inactive but still holds its name,
		// and its cgroup, until systemd has seen every process go.
		up, err := e.running(waitCtx, key)
		if err == nil && !up {
			if _, err = os.Stat(cgroup); errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err == nil {
				err = fmt.Errorf("its unit %s is still deactivating", unitName(key))
			}
		}
		select {
		case <-waitCtx.Done():
			if err == nil {
				err = fmt.Errorf("its unit %s is still active", unitName(key))
			}
			return fmt.Errorf("vm runtime: end VM %s after killing its processes: %w (%w)", key, err, waitCtx.Err())
		case <-time.After(powerOffPoll):
		}
	}
}

// wait blocks until Main of the current boot exits, the VM is saved, or a
// later boot starts. On a VM that never booted it waits for the first boot.
func (e *engine) wait(ctx context.Context, key string) (runtime.ExitStatus, error) {
	boot := -1
	for {
		rec, err := e.load(key)
		if err != nil {
			return runtime.ExitStatus{}, err
		}
		if boot < 0 && rec.Booted {
			boot = rec.Boots
		}
		if rec.Exited || (boot >= 0 && rec.Boots != boot) {
			return runtime.ExitStatus{Code: rec.ExitCode}, nil
		}
		if rec.Booted && !e.flag(e.booting, key) {
			up, err := e.running(ctx, key)
			if err != nil {
				return runtime.ExitStatus{}, err
			}
			if !up {
				if code, err := e.lost(ctx, key); err != nil || code >= 0 {
					return runtime.ExitStatus{Code: code}, err
				}
				continue
			}
			if code, ok := e.waitMain(ctx, key, boot); ok {
				return runtime.ExitStatus{Code: code}, nil
			}
		}
		select {
		case <-ctx.Done():
			return runtime.ExitStatus{}, ctx.Err()
		case <-time.After(waitPoll):
		}
	}
}

// waitMain waits for Main of boot through the helper and finishes the VM;
// false means the wait ended first and the caller looks again. The helper's
// client retries a VM that died until its context ends, so the wait also
// ends when the unit does, or when Cloud Hypervisor reports that the guest
// rebooted on its own: its helper and Main are gone then.
func (e *engine) waitMain(ctx context.Context, key string, boot int) (int, bool) {
	h, err := e.helper(key)
	if err != nil {
		return 0, false
	}
	waitCtx, cancel, rebooted := e.whileUp(ctx, key)
	defer cancel()
	code, err := h.Process(guest.MainID).Wait(waitCtx)
	// A guest back from its reboot within a tick of whileUp answers at once
	// that it has no Main, so the event log is read here as well.
	gone := rebooted.Load() || (err != nil && e.rebooted(key))
	if err != nil && !gone {
		return 0, false
	}
	unlock := e.lock(key)
	defer unlock()
	rec, err := e.load(key)
	if err != nil {
		return 0, false
	}
	if rec.Exited || rec.Boots != boot {
		return rec.ExitCode, true
	}
	if gone {
		slog.Warn("vm runtime: the guest restarted on its own, which ends its VM", "vm", key)
		e.kill(context.WithoutCancel(ctx), key)
		rec.Exited, rec.ExitCode, rec.Lost = true, lostExitCode, true
		return lostExitCode, e.store(rec) == nil
	}
	if err := e.finish(ctx, rec, code); err != nil {
		return 0, false
	}
	return code, true
}

// whileUp is ctx ending as soon as the VM's unit stops or Cloud Hypervisor
// reports that the guest rebooted, for calls into the guest: the helper's
// client retries a VM that died until its context ends. The flag tells a
// reboot apart.
func (e *engine) whileUp(ctx context.Context, key string) (context.Context, context.CancelFunc, *atomic.Bool) {
	upCtx, cancel := context.WithCancel(ctx)
	rebooted := &atomic.Bool{}
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-upCtx.Done():
				return
			case <-tick.C:
				if e.rebooted(key) {
					rebooted.Store(true)
					cancel()
					return
				}
				if up, upErr := e.running(upCtx, key); upErr == nil && !up {
					cancel()
					return
				}
			}
		}
	}()
	return upCtx, cancel, rebooted
}

// rebooted reads Cloud Hypervisor's event log for a guest reset.
func (e *engine) rebooted(key string) bool {
	data, _ := readNoFollow(e.path(key, eventsFile))
	return rebootEvent.Match(data)
}

var rebootEvent = regexp.MustCompile(`"event":\s*"rebooting"`)

// lost records a booted VM whose unit is gone without an exit, and returns
// -1 when the VM turns out to run again.
func (e *engine) lost(ctx context.Context, key string) (int, error) {
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		return 0, err
	}
	defer unlock()
	rec, err := e.load(key)
	if err != nil {
		return 0, err
	}
	if rec.Exited {
		return rec.ExitCode, nil
	}
	up, err := e.running(ctx, key)
	if err != nil || up {
		return -1, err
	}
	rec.Exited, rec.ExitCode, rec.Lost = true, lostExitCode, true
	e.forgetHelper(key)
	return lostExitCode, e.store(rec)
}

// removeAll removes a VM's directory. Tests cut it short, as a server that
// stops does.
var removeAll = os.RemoveAll

// destroy removes the VM, every file it had and the shared disks only it
// read through; a missing VM is not an error. The key's lock stays: a caller
// may be waiting on it.
func (e *engine) destroy(ctx context.Context, key string) error {
	return e.destroyWithState(ctx, key, nil)
}

func (e *engine) destroyWithState(ctx context.Context, key string, visit func(*os.File, uint64, bool) error) error {
	if checkKey(key) != nil {
		return nil
	}
	unlock := e.lock(key)
	defer unlock()
	if _, err := os.Stat(e.dir(key)); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if e.quarantining(key) {
		return fmt.Errorf("vm runtime: VM %s is being quarantined and is kept", key)
	}
	e.stopRelay(key)
	e.stopHelperRelays(key)
	up, err := e.running(ctx, key)
	if err != nil {
		e.forgetHelper(key)
		return err
	}
	rec, loadErr := e.load(key)
	if visit != nil && loadErr != nil && !errors.Is(loadErr, runtime.ErrNotFound) {
		return loadErr
	}
	_ = e.thaw(key)
	// A lingering VM stops for good here: if it powers off clean, its cache
	// is promoted below as a stopped VM's is.
	if up && loadErr == nil && rec.Exited {
		if err = e.shutDown(ctx, rec, false); err != nil {
			return err
		}
		up = false
	}
	// The session's state disk outlives this VM: the guest's copies of the
	// home's logins leave it, and its unwritten data goes to it, first. A
	// paused VM can do neither; its halt or pause synced it. A wedged one
	// gets destroySyncTimeout, not a kill held up behind it.
	if up && loadErr == nil && rec.State.Path != "" {
		syncCtx, cancel := context.WithTimeout(ctx, destroySyncTimeout)
		if state, stateErr := newCHAPI(e.path(key, apiSocket)).state(syncCtx); stateErr == nil && state != "Paused" {
			e.removeSeeds(syncCtx, rec)
			e.syncGuest(syncCtx, key, 0)
		}
		cancel()
	}
	e.forgetHelper(key)
	// The record goes only once no process holds its unit id.
	if err = e.stopUnit(ctx, key); err != nil {
		return err
	}
	if visit != nil && loadErr == nil && rec.Booted {
		if rec.WakeCount == 0 {
			return errors.New("vm runtime: cannot capture a state disk without its wake count")
		}
		// A retry after a forced stop finds the unit down but no recorded exit.
		if up || !rec.Exited {
			rec.CacheSynced = false
		}
		if rec.State.Path == "" {
			err = visit(nil, rec.WakeCount, rec.CacheSynced)
		} else {
			err = visitState(rec, visit)
		}
		if err != nil {
			return fmt.Errorf("vm runtime: capture state before removing VM %s: %w", key, err)
		}
	}
	if loadErr == nil && !up {
		e.retireCache(rec)
	}
	// The copy goes first and the directory last: a destroy cut short
	// leaves either the VM whole or a directory with no record. The rescue
	// VM's record stays for endRescue: every rescue uses its one name, and
	// only the record proves what a destroy cut short left there.
	records := []string{e.path(key, recordFile), e.recordPath(key)}
	if loadErr == nil && rec.Kind == vmkind.Rescue {
		records = nil
	}
	for _, path := range records {
		if err = os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("vm runtime: remove VM %s: %w", key, err)
		}
	}
	if err = removeAll(e.dir(key)); err != nil {
		return fmt.Errorf("vm runtime: remove VM %s: %w", key, err)
	}
	e.mu.Lock()
	delete(e.fresh, key)
	delete(e.events, key)
	e.mu.Unlock()
	// The VM is gone either way; the hourly sweep retries what this one left.
	if err = e.cfg.Images.Sweep(); err != nil {
		slog.Warn("vm runtime: delete the disks only a removed VM used", "vm", key, "error", err)
	}
	return nil
}

func (e *engine) clearPause(rec *record) error {
	if rec.PauseTiming != nil {
		rec.PauseTiming = nil
		if err := e.store(rec); err != nil {
			return err
		}
		if err := syncDir(filepath.Dir(e.recordPath(rec.Key))); err != nil {
			return fmt.Errorf("vm runtime: sync pause of %s: %w", rec.Key, err)
		}
	}
	return nil
}

// pause freezes the session's processes, as Docker's pause freezes a
// container's, when the VM's checkouts live on its own disks: the git
// service outside the session keeps serving them, so a close can commit a
// paused session. Any other VM's vCPUs stop. The guest keeps its memory
// either way.
func (e *engine) pause(ctx context.Context, key string) error {
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	rec, err := e.requireRunning(ctx, key, "pause")
	if err != nil {
		return err
	}
	if err = e.clearPause(rec); err != nil {
		return err
	}
	if len(rec.CheckoutDisks) == 0 {
		e.syncState(ctx, rec)
		// As in save: a pause that lands is not left behind an error.
		err = newCHAPI(e.path(key, apiSocket)).pause(context.WithoutCancel(ctx))
	} else {
		err = e.freezeSession(ctx, rec)
	}
	if err != nil {
		return fmt.Errorf("vm runtime: pause VM %s: %w", key, err)
	}
	generation, _ := ctx.Value(workerGenerationKey{}).(int64)
	if generation > 0 && generation == rec.WorkerGeneration && rec.session() {
		rec.PauseTiming = &pauseTiming{Version: 1, Boots: rec.Boots, Wake: rec.WakeCount, Since: time.Now().UnixNano()}
		// The pause already succeeded. Missing timing leaves it unmeasured.
		if err = e.store(rec); err == nil {
			err = syncDir(filepath.Dir(e.recordPath(key)))
		}
		if err != nil {
			slog.Warn("vm runtime: record pause time", "vm", key, "error", err)
		}
	}
	return nil
}

// halt stops the vCPUs of key's VM through Cloud Hypervisor, which tells
// the guest kernel it was stopped; under a cgroup freeze of minutes the
// guest logs RCU stalls. The monitor runs on, so the unit's memory, the
// helper's connection and every stream through it stay as they are.
func (e *engine) halt(ctx context.Context, key string) error {
	unlock := e.lock(key)
	defer unlock()
	rec, err := e.requireRunning(ctx, key, "halt")
	if err != nil {
		return err
	}
	e.syncState(ctx, rec)
	// As in save: a pause that lands is not left behind an error.
	if err = newCHAPI(e.path(key, apiSocket)).pause(context.WithoutCancel(ctx)); err != nil {
		return fmt.Errorf("vm runtime: halt VM %s: %w", key, err)
	}
	return nil
}

// unhalt runs the vCPUs of key's VM again and sets the guest's clock, and
// starts no process on the host. A VM the memory brake froze meanwhile is
// thawed first: a frozen monitor answers nothing.
func (e *engine) unhalt(ctx context.Context, key string) error {
	unlock := e.lock(key)
	defer unlock()
	rec, err := e.load(key)
	if err != nil {
		return err
	}
	if err = e.reserveWake(rec); err != nil {
		return err
	}
	if e.frozen(key) {
		if err = e.thaw(key); err != nil {
			return err
		}
	}
	if err = newCHAPI(e.path(key, apiSocket)).resume(ctx); err != nil {
		return fmt.Errorf("vm runtime: unhalt VM %s: %w", key, err)
	}
	h, err := e.helper(key)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, helperCallTimeout)
	defer cancel()
	if err = h.SyncClock(ctx, time.Now()); err != nil {
		return fmt.Errorf("vm runtime: set the clock of VM %s: %w", key, err)
	}
	return nil
}

func (e *engine) resume(ctx context.Context, key string) error {
	unlock := e.lock(key)
	defer unlock()
	rec, err := e.requireRunning(ctx, key, "resume")
	if err != nil {
		return err
	}
	// A frozen VM can also be halted, as after a failed save.
	if !rec.Frozen || e.halted(ctx, key) {
		err = e.resumeGuest(ctx, rec)
	}
	if err == nil && rec.Frozen {
		err = e.thawSession(ctx, rec)
	}
	if err != nil {
		return fmt.Errorf("vm runtime: resume VM %s: %w", key, err)
	}
	return nil
}

// freezeSession records the freeze first, so a server that dies mid-call
// reads the session as paused and Resume thaws it. A freeze the guest did
// not answer is thawed back, as runc thaws a failed pause, so the session
// runs on; only a thaw that fails too leaves it read as paused.
func (e *engine) freezeSession(ctx context.Context, rec *record) error {
	h, err := e.helper(rec.Key)
	if err != nil {
		return err
	}
	rec.Frozen = true
	if err = e.store(rec); err != nil {
		return err
	}
	freezeCtx, cancel := context.WithTimeout(ctx, sessionFreezeTimeout)
	err = h.FreezeSession(freezeCtx, true)
	cancel()
	if errors.Is(err, guest.ErrNotFrozen) {
		// No thaw can fail this back into a session that reads paused,
		// which nothing could resume: the scheduler takes it for running.
		rec.Frozen = false
		return errors.Join(err, e.store(rec))
	}
	if err != nil {
		return errors.Join(err, e.thawSession(context.WithoutCancel(ctx), rec))
	}
	return nil
}

// thawSession is bounded, so a guest that stopped answering cannot hold the
// VM's lock. A helper that cannot freeze never froze the session.
func (e *engine) thawSession(ctx context.Context, rec *record) error {
	h, err := e.helper(rec.Key)
	if err != nil {
		return err
	}
	if err = e.reserveWake(rec); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, helperCallTimeout)
	defer cancel()
	if err = h.FreezeSession(ctx, false); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		return err
	}
	rec.Frozen = false
	return e.store(rec)
}

// inspect answers from the record and the unit, never from the guest.
func (e *engine) inspect(ctx context.Context, key string) (runtime.ContainerInfo, error) {
	rec, err := e.current(ctx, key)
	if err != nil {
		return runtime.ContainerInfo{}, err
	}
	info := runtime.ContainerInfo{
		Image: rec.Image, ImageID: rec.Base.ID, User: rec.User, Env: append([]string(nil), rec.Env...), MountTargets: mountTargets(rec),
		Fingerprint: rec.Fingerprint, Exited: rec.Exited,
	}
	if rec.Exited {
		info.ExitCode = rec.ExitCode
	}
	return info, nil
}

// current is key's record with a booted VM whose unit is gone recorded as
// lost.
func (e *engine) current(ctx context.Context, key string) (*record, error) {
	rec, err := e.load(key)
	if err != nil {
		return nil, err
	}
	if rec.Booted && !rec.Exited && !e.flag(e.booting, key) {
		up, err := e.running(ctx, key)
		if err != nil {
			return nil, err
		}
		if !up {
			if code, err := e.lost(ctx, key); err != nil {
				return nil, err
			} else if code >= 0 {
				rec.Exited, rec.ExitCode = true, code
			}
		}
	}
	return rec, nil
}

func mountTargets(rec *record) []string {
	var targets []string
	for _, m := range append(slices.Clone(rec.Checkouts), rec.Mounts...) {
		targets = append(targets, m.ContainerPath)
	}
	for _, c := range rec.CheckoutDisks {
		targets = append(targets, c.Target)
	}
	return targets
}

func (e *engine) find(key string) (runtime.ID, error) {
	if _, err := e.load(key); err != nil {
		return "", err
	}
	return runtime.ID(idPrefix + key), nil
}

// initPID is the VM monitor's PID, whose cgroup is the VM's unit.
func (e *engine) initPID(ctx context.Context, key string) (int, error) {
	if _, err := e.load(key); err != nil {
		return 0, err
	}
	st, err := e.units.State(ctx, unitName(key))
	if err != nil || !st.Active {
		return 0, err
	}
	return st.MainPID, nil
}

func (e *engine) containerIP(ctx context.Context, key string) (string, error) {
	rec, err := e.requireRunning(ctx, key, "address")
	if err != nil {
		return "", err
	}
	if rec.Net == offline {
		return "", fmt.Errorf("vm runtime: VM %s has no network", key)
	}
	_, addr := netAddrs(rec.Net)
	return addr.String(), nil
}
