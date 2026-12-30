package vm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
)

const (
	// restoreTimeout bounds a wake's load, which maps the saved memory and
	// reads none of it.
	restoreTimeout     = 60 * time.Second
	syncTimeout        = 30 * time.Second
	destroySyncTimeout = 5 * time.Second
	// Free page reporting hands the guest's free memory to the host in
	// passes 2 s apart, each about a sixteenth of it, so a check every
	// engine.reportPoll, 4 s, spans a pass; one that freed under
	// reportSettled ends the wait. The kernel's own estimate for all of it
	// is about 30 s.
	reportSettled = 16 << 20
	reportTimeout = 40 * time.Second
	// restorePoll is how often a restore asks Cloud Hypervisor whether it
	// holds the VM, which takes no process, unlike asking the unit.
	restorePoll = 10 * time.Millisecond
	// snapshotRate is the slowest write a snapshot gets time for: a 24 GiB
	// guest gets over 20 minutes. A monitor still busy after that is taken
	// to hang; the VM it holds paused is resumed by the next wake.
	snapshotRate = 20 << 20
)

// save pauses the VM, writes its memory and device state to the snapshot
// directory and ends the monitor. A VM with a checkout is refused: its
// checkouts are virtio-fs shares, and a fresh virtiofsd after restore knows
// none of the guest's open files, so every access to them fails with EBADF.
// A frozen VM is thawed only for its monitor to pause it, and saved with
// what it holds: a sync would let its guest run, and take memory, first.
//
// The new state is written beside the old one and takes its place in one
// rename, before the record says saved: a guest a wake resumed is mapped
// from the old state's memory file until its monitor ends, and Cloud
// Hypervisor writes the new file as a clone of that one plus the pages the
// guest changed.
func (e *engine) save(ctx context.Context, key string) error {
	unlock := e.lock(key)
	defer unlock()
	rec, err := e.requireRunning(ctx, key, "save")
	if err != nil {
		return err
	}
	if rec.Growth != nil {
		return fmt.Errorf("vm runtime: save VM %s: the increase to %d MiB is unconfirmed", key, rec.Growth.TargetMiB)
	}
	if rec.CaptureMain {
		return fmt.Errorf("vm runtime: save VM %s: it runs a capture's stand-in for its command, nothing of its session", key)
	}
	// A guest back from a restart holds none of the session's processes;
	// a restore of it takes the event log as the proof.
	if e.rebooted(key) {
		return fmt.Errorf("vm runtime: save VM %s: its guest restarted, so it no longer holds the session%s", key, e.logTail(key))
	}
	booted, err := readLaunch(e.dir(key))
	if err != nil {
		return err
	}
	// A wake requires the whole memory file to map privately. That has
	// not been verified for the extra ranges of a virtio-mem device.
	if booted.virtioMem() {
		return fmt.Errorf("vm runtime: save VM %s: restoring a virtio-mem VM from disk is unsupported", key)
	}
	if len(booted.Shares) > 0 {
		sources := make([]string, len(booted.Shares))
		for i, s := range booted.Shares {
			sources[i] = s.Source
		}
		return fmt.Errorf("vm runtime: cannot save VM %s: it shares %s over virtio-fs, which would come back unusable after a restore", key, strings.Join(sources, ", "))
	}
	frozen := e.frozen(key)
	if frozen {
		if err = e.thaw(key); err != nil {
			return err
		}
	}
	api := newCHAPI(e.path(key, apiSocket))
	state, err := api.state(ctx)
	if err != nil {
		return fmt.Errorf("vm runtime: save VM %s: %w", key, err)
	}
	// Cloud Hypervisor refuses to pause a paused VM; one the caller paused
	// stays paused if the save fails, and cannot sync first.
	paused := state == "Paused"
	synced := false
	if !paused && !frozen {
		_, synced = e.syncGuest(ctx, key, 0)
	}
	if synced {
		// The second sync writes what the session wrote during the wait.
		e.awaitReported(ctx, key)
		var free guest.FreeFrames
		if ctx.Err() != nil {
			synced = false
		} else if free, synced = e.syncGuest(ctx, key, e.listBytes(key)); synced {
			e.punch(ctx, rec, free)
		}
	}
	if synced && rec.Cache.Path != "" {
		rec.CacheUse = e.cacheUse(ctx, key)
	}
	if !paused {
		// The guest still runs, so a caller that gave up loses nothing. A
		// frozen VM was thawed for this save and is saved all the same.
		if err = ctx.Err(); err != nil && !frozen {
			return fmt.Errorf("vm runtime: save VM %s: %w", key, err)
		}
		// Not cut short: a pause that lands after its caller gave up would
		// leave the guest stopped behind an error.
		if err = api.pause(context.WithoutCancel(ctx)); err != nil {
			return fmt.Errorf("vm runtime: save VM %s: %w", key, err)
		}
	}
	resumeAfter := func(cause error) error {
		if paused {
			return fmt.Errorf("vm runtime: save VM %s: %w", key, cause)
		}
		return e.resumeAfter(ctx, rec, cause)
	}
	dir, next := e.path(key, snapshotDir), e.path(key, nextSnapshotDir)
	// failed removes what the save wrote before the guest runs again and
	// its unit's limit counts once more.
	failed := func(cause error) error {
		return resumeAfter(errors.Join(cause, os.RemoveAll(next)))
	}
	if err = e.dropSnapshots(key, false); err != nil {
		return failed(err)
	}
	if err = os.Mkdir(next, 0o700); err != nil {
		return failed(err)
	}
	// The snapshot's page cache is charged to the unit, and at the unit's
	// limit the kernel kills the monitor. The guest is paused and takes no
	// more memory, so the limit is off until resumeGuest runs it again.
	if err = e.units.SetProperty(context.WithoutCancel(ctx), unitName(key), "MemoryMax=infinity"); err != nil {
		return failed(err)
	}
	logged := e.monitorLogSize(key)
	// Not cut short with ctx: a monitor cut off goes on writing, and answers
	// no resume until it is done.
	snapCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), chAPITimeout+time.Duration(unitMemoryMiB(rec)<<20/snapshotRate)*time.Second)
	err = api.snapshot(snapCtx, next)
	cancel()
	if err == nil {
		err = syncSnapshot(next)
	}
	if err == nil {
		err = swapSnapshot(next, dir)
	}
	if err != nil {
		return failed(err)
	}
	beforeSave := *rec
	rec.Saved, rec.Resumed, rec.Exited, rec.ExitCode = true, nil, true, killedExitCode
	rec.CacheSynced = synced
	if err = e.store(rec); err != nil {
		*rec = beforeSave
		return failed(errors.Join(err, swapSnapshot(dir, next)))
	}
	e.forgetHelper(key)
	if err = api.shutdownVMM(ctx); err != nil {
		err = e.units.Stop(context.WithoutCancel(ctx), unitName(key))
	} else {
		err = e.awaitStopped(ctx, key)
	}
	e.warnLogged(key, logged, "restore source not cloned")
	// The state the guest was mapped from, once its monitor is gone. The
	// save is committed: what stays is removed by the next wake or stop.
	if removeErr := os.RemoveAll(next); removeErr != nil {
		slog.Warn("vm runtime: the state a save replaced stays on disk until the VM next wakes or stops", "vm", key, "error", removeErr)
	}
	return err
}

// punch punches the frames a woken guest listed as free out of its memory
// file and logs why not, when it did not: the save goes on either way.
func (e *engine) punch(ctx context.Context, rec *record, free guest.FreeFrames) {
	var punched uint64
	err := errors.New(free.Error)
	if free.Error == "" {
		punched, err = e.punchFree(ctx, rec, free.Bits)
	}
	if err != nil {
		slog.Warn("vm runtime: nothing punched out of the memory file before a save, which is larger for it", "vm", rec.Key,
			"free_frame_bytes", len(free.Bits), "punched_bytes", punched, "error", err)
	}
}

// listBytes is the size of the list of free frames a save asks key's guest
// for: that of the memory its last saved state names, which a woken guest
// is mapped from. A guest that never slept has none and is asked for no
// list.
func (e *engine) listBytes(key string) int {
	ranges, err := savedRanges(e.path(key, snapshotDir))
	if err != nil {
		return 0
	}
	return frameBytes(ranges)
}

// dropSnapshots removes what no save or wake under way reads: the state a
// save was writing or replaced, the state a wake of an older release used
// and, with saved set, the saved state itself, which is also the file a
// woken guest's memory is mapped from. saved is for a VM whose monitor has
// ended and that will not be restored. A guest still mapped from a file
// this unlinks, as after a save that died between its rename and its
// record, keeps the file for as long as its monitor holds it open.
func (e *engine) dropSnapshots(key string, saved bool) error {
	err := errors.Join(os.RemoveAll(e.path(key, nextSnapshotDir)), os.RemoveAll(e.path(key, usedSnapshotDir)))
	if saved {
		err = errors.Join(err, os.RemoveAll(e.path(key, snapshotDir)))
	}
	if err != nil {
		return fmt.Errorf("vm runtime: discard saved state: %w", err)
	}
	return nil
}

func (e *engine) monitorLogSize(key string) int64 {
	info, err := os.Lstat(e.path(key, monitorLog))
	if err != nil {
		return 0
	}
	return info.Size()
}

// warnLogged logs each of phrases that Cloud Hypervisor wrote to key's
// monitor log after its first from bytes: its own warnings that a save
// wrote, or will write, all of the guest's memory.
func (e *engine) warnLogged(key string, from int64, phrases ...string) {
	data, err := readNoFollow(e.path(key, monitorLog))
	if err != nil || int64(len(data)) < from {
		return
	}
	for _, phrase := range phrases {
		if strings.Contains(string(data[from:]), phrase) {
			slog.Warn("vm runtime: Cloud Hypervisor reports a save that writes all of the guest's memory", "vm", key, "log", phrase)
		}
	}
}

// syncGuest writes the guest's dirty data to the VM's disks, so a saved
// cache disk that is never restored, or a database disk the next VM takes
// over, holds what the session wrote. With frameBytes above 0 it also returns the
// page frames the guest holds free, in a list of about frameBytes.
func (e *engine) syncGuest(ctx context.Context, key string, frameBytes int) (guest.FreeFrames, bool) {
	var free guest.FreeFrames
	h, err := e.helper(key)
	if err == nil {
		syncCtx, cancel := context.WithTimeout(ctx, syncTimeout)
		free, err = h.Sync(syncCtx, frameBytes)
		cancel()
	}
	if err != nil {
		slog.Warn("vm runtime: sync the guest's disks; a cache saved now will not be promoted", "vm", key, "error", err)
		return free, false
	}
	return free, true
}

// awaitReported waits while the host gets back the page cache Sync freed
// in the guest, so the save writes only what the session uses.
func (e *engine) awaitReported(ctx context.Context, key string) {
	dir := e.cgroup(key)
	held, err := sysstats.CgroupWorkingSet(dir)
	for deadline := time.Now().Add(reportTimeout); err == nil && time.Now().Before(deadline); {
		select {
		case <-ctx.Done():
			return
		case <-time.After(e.reportPoll):
		}
		var now uint64
		if now, err = sysstats.CgroupWorkingSet(dir); err == nil && held < now+reportSettled {
			return
		}
		held = now
	}
}

// syncSnapshot makes the snapshot durable before the record says it is
// saved, so a crash cannot leave a saved VM whose memory file is short.
func syncSnapshot(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	paths := []string{dir}
	for _, entry := range entries {
		paths = append(paths, filepath.Join(dir, entry.Name()))
	}
	for _, path := range paths {
		f, openErr := os.Open(path)
		if openErr != nil {
			return openErr
		}
		if err = errors.Join(f.Sync(), f.Close()); err != nil {
			return fmt.Errorf("vm runtime: sync %s: %w", path, err)
		}
	}
	return nil
}

// savedMemory is the disk the saved state of a VM holds, once a save or
// restore under way has finished. Cloud Hypervisor writes only the memory
// the host held for the guest, and a restore loads all of it back. A saved
// state that cannot be read counts as the unit's cap, as memoryUse counts
// a cgroup it cannot read; one that is gone counts nothing, since the wake
// then starts the VM from its disks. One whose lock ctx ends waiting for
// also counts as the cap.
func (e *engine) savedMemory(ctx context.Context, key string) (uint64, error) {
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		if rec, loadErr := e.load(key); loadErr == nil {
			return uint64(unitMemoryMiB(rec)) << 20, err
		}
		return 0, err
	}
	defer unlock()
	rec, err := e.load(key)
	if errors.Is(err, runtime.ErrNotFound) {
		return 0, nil
	}
	if err != nil || !rec.Saved {
		return 0, err
	}
	entries, err := os.ReadDir(e.path(key, snapshotDir))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	var n int64
	for _, entry := range entries {
		info, infoErr := entry.Info()
		if infoErr != nil {
			err = infoErr
			break
		}
		n += info.Sys().(*syscall.Stat_t).Blocks * 512
	}
	if err != nil {
		return uint64(unitMemoryMiB(rec)) << 20, fmt.Errorf("vm runtime: saved memory of VM %s: %w", key, err)
	}
	return uint64(n), nil
}

func (e *engine) resumeAfter(ctx context.Context, rec *record, cause error) error {
	if err := e.resumeGuest(context.WithoutCancel(ctx), rec); err != nil {
		return fmt.Errorf("vm runtime: save VM %s: %w; and its resume: %w", rec.Key, cause, err)
	}
	return fmt.Errorf("vm runtime: save VM %s: %w", rec.Key, cause)
}

// resumeGuest starts the stopped vCPUs of rec's VM and sets its unit's
// memory limit, which a save turned off for its snapshot. A limit under the
// snapshot's page cache gets the monitor killed, so the limit comes last: a
// monitor still writing answers no resume until it is done, and the files
// of a snapshot that saved nothing, which a server that stopped mid-save
// left, take their page cache with them. The snapshot directory stays: a
// woken guest's memory is mapped from it.
func (e *engine) resumeGuest(ctx context.Context, rec *record) error {
	if err := e.reserveWake(rec); err != nil {
		return err
	}
	if err := newCHAPI(e.path(rec.Key, apiSocket)).resume(ctx); err != nil {
		return err
	}
	err := e.dropSnapshots(rec.Key, false)
	if err == nil {
		err = e.units.SetProperty(context.WithoutCancel(ctx), unitName(rec.Key), "MemoryMax="+strconv.FormatInt(unitMemoryMiB(rec)<<20, 10))
	}
	if err != nil {
		return fmt.Errorf("it runs, and its unit keeps no memory limit: %w", err)
	}
	return nil
}

func (e *engine) awaitStopped(ctx context.Context, key string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), powerOffTimeout)
	defer cancel()
	for {
		up, err := e.running(ctx, key)
		if err == nil && !up {
			return nil
		}
		select {
		case <-ctx.Done():
			return e.units.Stop(context.WithoutCancel(ctx), unitName(key))
		case <-time.After(waitPoll):
		}
	}
}

// restore starts the monitor on the saved state, resumes the guest and sets
// its clock. Cloud Hypervisor maps the saved memory file copy-on-write and
// reads none of it: the guest reads a page from the file when it first
// touches it, and what it writes stays in memory of its own. The file is
// never written while the record says saved, and stays where it is for as
// long as the woken guest runs. The saved state matches the
// disks only until the guest writes one, so the record holds the disks'
// times from before the resume, and reads running from then on: a server
// that stops before the answer leaves a running VM, which the next one saves
// again. A guest that dies before it answers, or with the server, is
// restored again while those times stand; once one moved, the saved state
// is dropped: a second restore would pair old memory with newer disks. A
// guest that still runs is never killed for a later error or the caller's
// ctx ending. A VM with a virtio-fs share is never saved.
func (e *engine) restore(ctx context.Context, key string) error {
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	rec, err := e.load(key)
	if err != nil {
		return err
	}
	if !rec.Saved {
		return fmt.Errorf("vm runtime: restore VM %s: %w", key, runtime.ErrNotSaved)
	}
	up, err := e.running(ctx, key)
	if err != nil {
		return err
	}
	api := newCHAPI(e.path(key, apiSocket))
	dir := e.path(key, snapshotDir)
	// Not ended with ctx: what follows a resume decides what the record
	// says of a guest that ran.
	after := context.WithoutCancel(ctx)
	// moved is why the saved state no longer matches the disks, if it does not.
	moved := func() error {
		now, timesErr := diskTimes(dir)
		if timesErr == nil && !maps.Equal(rec.Resumed, now) {
			timesErr = errors.New("its guest wrote its disks")
		}
		return timesErr
	}
	drop := func(cause, why error) error {
		rec.Saved, rec.Resumed, rec.Exited, rec.ExitCode = false, nil, true, lostExitCode
		dropErr := e.store(rec)
		if dropErr == nil {
			dropErr = os.RemoveAll(dir)
		}
		return errors.Join(fmt.Errorf("%w; %w, so its saved state is dropped: %w", cause, why, runtime.ErrNotSaved), dropErr)
	}
	keep := func(cause error) error {
		rec.Resumed, rec.Exited = nil, true
		return errors.Join(cause, e.store(rec))
	}
	// A monitor an earlier restore resumed holds the guest, which only has
	// to answer. Any other holds it paused at the saved state, as a server
	// that stopped mid-restore or mid-save left it.
	if !up || rec.Resumed == nil {
		if rec.Resumed != nil {
			if why := moved(); why != nil {
				return drop(fmt.Errorf("vm runtime: restore VM %s: the guest an earlier wake resumed is gone", key), why)
			}
		}
		if up {
			e.kill(ctx, key)
		}
		if err = e.loadSaved(ctx, rec); err != nil {
			return err
		}
		if rec.Resumed, err = diskTimes(dir); err == nil {
			rec.Exited = false
			rec.CacheRan, rec.CacheSynced = rec.Cache.Path != "", false
			err = e.reserveWake(rec)
		}
		if err != nil {
			e.kill(after, key)
			return err
		}
	}
	live, cancel := context.WithTimeout(after, BootTimeout)
	defer cancel()
	// The resume and the wait for the resumed guest's answer are also the
	// caller's to end, with ctx's own error: a guest left paused has not
	// run, and one that has not answered runs on, and the record reads it
	// running.
	answer, stopAnswer := context.WithCancel(live)
	defer stopAnswer()
	if deadline, ok := ctx.Deadline(); ok {
		var stopAtDeadline context.CancelFunc
		answer, stopAtDeadline = context.WithDeadline(answer, deadline)
		defer stopAtDeadline()
	}
	state := func(ctx context.Context) string {
		s, _ := api.state(ctx)
		return s
	}
	// A guest still paused has not run, so a refused resume is tried again.
	var resumeErr error
	for try := 0; try < 3 && answer.Err() == nil && state(answer) != "Running"; try++ {
		resumeErr = api.resume(answer)
	}
	stuck := state(live) == "Paused"
	if stuck && resumeErr == nil {
		resumeErr = answer.Err()
	}
	runtime.Step(ctx, "resume")
	defer context.AfterFunc(ctx, func() {
		if errors.Is(ctx.Err(), context.Canceled) {
			stopAnswer()
		}
	})()
	var h helper
	if stuck {
		err = errors.Join(fmt.Errorf("vm runtime: resume restored VM %s: it stays paused%s", key, e.logTail(key)), resumeErr)
	} else if h, err = e.helper(key); err == nil {
		err = e.waitHelper(answer, key, h)
		runtime.Step(ctx, "helper")
	}
	if err == nil {
		if err = h.SyncClock(answer, time.Now()); err != nil {
			err = fmt.Errorf("vm runtime: set the clock of restored VM %s: %w", key, err)
		}
	}
	if err != nil {
		if alive, aliveErr := e.running(after, key); stuck || e.rebooted(key) || aliveErr == nil && !alive {
			// A paused guest writes nothing more; Cloud Hypervisor may write
			// a disk as it closes it, so the times are read before the kill.
			held := stuck || api.pause(live) == nil
			why := moved()
			e.kill(after, key)
			if !held {
				why = moved()
			}
			if why != nil {
				return drop(err, why)
			}
			return keep(err)
		}
	}
	rec.Saved, rec.Resumed, rec.Exited = false, nil, false
	return errors.Join(err, e.store(rec))
}

// loadSaved starts a monitor on rec's saved state and waits until it holds
// the guest, still paused, with its memory mapped from the saved memory
// file. A guest whose memory Cloud Hypervisor copied instead is refused:
// its next save would write all of it, and nothing would say so.
func (e *engine) loadSaved(ctx context.Context, rec *record) error {
	key := rec.Key
	dir := e.path(key, snapshotDir)
	if err := e.dropSnapshots(key, false); err != nil {
		return err
	}
	if err := privateMemory(dir); err != nil {
		return err
	}
	// The guest's mounts were made at boot: the shares keep the indexes
	// they had then, whatever the host holds now. The paths bound into the
	// unit come from the record, as at a cold boot.
	booted, err := readLaunch(e.dir(key))
	if err != nil {
		return err
	}
	// The restore does not boot the kernel, so a missing one only goes
	// unbound.
	kernel, err := e.cfg.Images.Kernel()
	if err != nil {
		kernel = ""
	}
	l := launch{Home: booted.Home, Reveal: recordReveal(booted.Reveal, revealPaths(e.dir(key), kernel, rec, recordPlan(rec))), Args: []string{
		"--api-socket", "path=" + e.path(key, apiSocket), "--event-monitor", "path=" + e.path(key, eventsFile),
		"--restore", "source_url=file://" + dir + ",memory_restore_mode=copyonwrite",
	}}
	if rec.Net != offline {
		if err = e.ensureNetwork(ctx); err != nil {
			return fmt.Errorf("vm runtime: restore VM %s: %w: %w", key, runtime.ErrNotLoaded, err)
		}
	}
	runtime.Step(ctx, "network")
	if err = e.launch(ctx, rec, l); err != nil {
		return err
	}
	runtime.Step(ctx, "unit")
	loadCtx, cancel := context.WithTimeout(ctx, restoreTimeout)
	err = e.awaitRestored(loadCtx, key, newCHAPI(e.path(key, apiSocket)))
	cancel()
	e.stepHypervisor(ctx, key)
	runtime.Step(ctx, "restore")
	if err == nil {
		if err = e.mapsSaved(ctx, key); err != nil {
			err = fmt.Errorf("vm runtime: restore VM %s: its memory is not mapped from the saved memory file: %w%s", key, err, e.logTail(key))
		}
	}
	if err == nil {
		err = e.routeHelpers(ctx, rec)
	}
	if err != nil {
		e.kill(context.WithoutCancel(ctx), key)
		return err
	}
	// Each launch starts the monitor's log again.
	e.warnLogged(key, 0, "snapshots will write all guest memory")
	return nil
}

// mapsSaved is nil when key's Cloud Hypervisor maps the guest's memory
// privately from the memory file of its saved state.
func (e *engine) mapsSaved(ctx context.Context, key string) error {
	dir := e.path(key, snapshotDir)
	ranges, err := savedRanges(dir)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, memoryFile), os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return e.mappedPrivately(ctx, key, f, ranges)
}

// diskTimes is when each disk the saved guest in dir may write was last
// written, from the VM configuration Cloud Hypervisor saved with it.
func diskTimes(dir string) (map[string]int64, error) {
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return nil, fmt.Errorf("vm runtime: saved VM configuration: %w", err)
	}
	var cfg struct {
		Disks []struct {
			Path     string `json:"path"`
			Readonly bool   `json:"readonly"`
		} `json:"disks"`
	}
	if err = json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("vm runtime: saved VM configuration: %w", err)
	}
	times := map[string]int64{}
	for _, d := range cfg.Disks {
		if d.Readonly || d.Path == "" {
			continue
		}
		info, err := os.Stat(d.Path)
		if err != nil {
			return nil, fmt.Errorf("vm runtime: saved VM's disk: %w", err)
		}
		times[d.Path] = info.ModTime().UnixNano()
	}
	if len(times) == 0 {
		return nil, fmt.Errorf("vm runtime: saved VM configuration in %s names no disk the guest writes", dir)
	}
	return times, nil
}

// awaitRestored waits until Cloud Hypervisor holds the restored, still
// paused VM.
func (e *engine) awaitRestored(ctx context.Context, key string, api chAPI) error {
	asked := time.Now()
	for {
		state, err := api.state(ctx)
		if err == nil && state == "Paused" {
			return nil
		}
		if time.Since(asked) >= waitPoll {
			asked = time.Now()
			if up, upErr := e.running(ctx, key); upErr == nil && !up {
				return fmt.Errorf("vm runtime: VM %s stopped while restoring%s", key, e.logTail(key))
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("vm runtime: restore VM %s: %w (last state %q, %v)%s", key, ctx.Err(), state, err, e.logTail(key))
		case <-time.After(restorePoll):
		}
	}
}
