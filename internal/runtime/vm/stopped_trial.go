//go:build inventorytrial

package vm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/vmkind"
)

// WithStoppedTrial shows visit the state disk of a team's session VM that
// stopped at wake, read-only, with the wake and the clean bit its record
// holds on disk, and keeps the VM's lock until visit returns: no boot,
// restore, stop or destroy of the VM runs meanwhile. statePath and
// checkoutPath are the VM's state disk and its one checkout disk as its
// record names them. A helper that lingers after Main exited is powered off
// first, as a boot powers it off, which writes the clean bit read afterwards.
// No disk is removed and no guest is started.
//
// visit runs under the lock: a call it makes to this VM waits for itself.
func (h *Host) WithStoppedTrial(ctx context.Context, key, statePath, checkoutPath string, wake uint64, visit func(*os.File, uint64, bool) error) error {
	e := h.e
	if visit == nil {
		return stoppedTrialRefusal(key, "no visit was given")
	}
	if err := h.stoppedTrialCall(key, statePath, checkoutPath, wake); err != nil {
		return err
	}
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	if err = ctx.Err(); err != nil {
		return err
	}
	rec, err := h.stoppedTrialRecord(key, statePath, checkoutPath, wake)
	if err != nil {
		return err
	}
	up, err := e.running(ctx, key)
	if err != nil {
		return err
	}
	if up {
		// A power-off thaws the unit and asks its guest, and a guest in a
		// frozen slice answers nothing.
		if e.frozen(key) {
			return stoppedTrialRefusal(key, "its helper lingers in a frozen unit")
		}
		if h.groupFrozen(key) {
			return stoppedTrialRefusal(key, "its helper lingers: %w", ErrGroupFrozen)
		}
		if err = e.shutDown(ctx, rec, false); err != nil {
			return err
		}
		if rec, err = h.stoppedTrialRecord(key, statePath, checkoutPath, wake); err != nil {
			return err
		}
	}
	if err = h.stoppedTrialDown(ctx, key); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	clean := rec.CacheSynced
	if err = visitState(rec, visit); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// Another process on the same data directory holds none of these locks.
	if rec, err = h.stoppedTrialRecord(key, statePath, checkoutPath, wake); err != nil {
		return err
	}
	if rec.CacheSynced != clean {
		return stoppedTrialRefusal(key, "its record changed during the visit")
	}
	return h.stoppedTrialDown(ctx, key)
}

// stoppedTrialCall refuses a call that does not name a team's VM, a wake
// above zero and two whole, different disk paths.
func (h *Host) stoppedTrialCall(key, statePath, checkoutPath string, wake uint64) error {
	if err := checkKey(key); err != nil {
		return err
	}
	if h.e.place(key).team == "" {
		return stoppedTrialRefusal(key, "its key is not a team's")
	}
	if wake == 0 {
		return stoppedTrialRefusal(key, "a stopped VM has a wake above zero")
	}
	for _, path := range []string{statePath, checkoutPath} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return stoppedTrialRefusal(key, "%q is not a whole path", path)
		}
	}
	if statePath == checkoutPath {
		return stoppedTrialRefusal(key, "the state disk and the checkout disk are one path")
	}
	return nil
}

func stoppedTrialRefusal(key, format string, args ...any) error {
	return fmt.Errorf("vm runtime: stopped trial of VM %s: %w", key, fmt.Errorf(format, args...))
}

// stoppedTrialRecord is key's record as it is on disk, refused unless it is
// that of a team's session that booted, stopped at wake and keeps exactly
// these two disks. load is not used: it counts a booted VM with no recorded
// wake as on its first, and reads a record an earlier release left.
func (h *Host) stoppedTrialRecord(key, statePath, checkoutPath string, wake uint64) (*record, error) {
	e := h.e
	data, err := os.ReadFile(e.recordPath(key))
	if err != nil {
		return nil, fmt.Errorf("vm runtime: stopped trial of VM %s: read its record: %w", key, err)
	}
	var rec record
	if err = json.Unmarshal(data, &rec); err != nil {
		return nil, fmt.Errorf("vm runtime: stopped trial of VM %s: decode its record: %w", key, err)
	}
	if rec.Key != key || rec.Kind != vmkind.Session || runtime.EnvValue(rec.Env, coordtransport.RunIDEnv) != e.place(key).name {
		return nil, stoppedTrialRefusal(key, "its record is not that of this team's session")
	}
	if e.flag(e.booting, key) {
		return nil, stoppedTrialRefusal(key, "it boots")
	}
	if !rec.Booted || !rec.Exited || rec.Lost || rec.CaptureMain {
		return nil, stoppedTrialRefusal(key, "its record does not say that its session booted and that its main process exited")
	}
	if rec.Saved || rec.Resumed != nil || rec.Frozen {
		return nil, stoppedTrialRefusal(key, "it is saved, mapped from a saved state or paused")
	}
	for _, name := range []string{snapshotDir, nextSnapshotDir, usedSnapshotDir} {
		if _, err = os.Lstat(e.path(key, name)); err == nil {
			return nil, stoppedTrialRefusal(key, "it holds a saved state in %s", name)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("vm runtime: stopped trial of VM %s: %w", key, err)
		}
	}
	if rec.WakeCount != wake {
		return nil, stoppedTrialRefusal(key, "its recorded wake is %d, not %d", rec.WakeCount, wake)
	}
	if rec.State.Path != statePath {
		return nil, stoppedTrialRefusal(key, "its state disk is not %s", statePath)
	}
	if len(rec.Checkouts) != 0 || len(rec.CheckoutDisks) != 1 || rec.CheckoutDisks[0].Disk.Path != checkoutPath {
		return nil, stoppedTrialRefusal(key, "its only checkout is not the disk %s", checkoutPath)
	}
	for _, path := range []string{statePath, checkoutPath} {
		var info fs.FileInfo
		if info, err = os.Lstat(path); err != nil {
			return nil, fmt.Errorf("vm runtime: stopped trial of VM %s: %w", key, err)
		}
		if !info.Mode().IsRegular() {
			return nil, stoppedTrialRefusal(key, "%s is not a regular file", path)
		}
	}
	return &rec, nil
}

// stoppedTrialDown is an error while key's unit is active or, as in cut,
// still holds its control group.
func (h *Host) stoppedTrialDown(ctx context.Context, key string) error {
	up, err := h.e.running(ctx, key)
	if err != nil {
		return err
	}
	if up {
		return fmt.Errorf("vm runtime: stopped trial of VM %s: its unit %s is active", key, unitName(key))
	}
	if _, err = os.Stat(h.e.cgroup(key)); err == nil {
		return fmt.Errorf("vm runtime: stopped trial of VM %s: its unit %s is still deactivating", key, unitName(key))
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("vm runtime: stopped trial of VM %s: %w", key, err)
	}
	return nil
}
