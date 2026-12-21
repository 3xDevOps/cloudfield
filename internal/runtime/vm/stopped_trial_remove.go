//go:build inventorytrial

package vm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// RemoveStoppedTrial removes the team's session VM key, which stopped at
// wake and is down already, once verify accepts its state disk, and then
// calls finish, all under the VM's lock: no boot, restore, stop or destroy
// of the VM runs from the first check to the return of finish. statePath and
// checkoutPath are the VM's state disk and its one checkout disk as its
// record names them.
//
// It powers nothing off and starts nothing: a helper that lingers, a frozen
// slice, and a VM whose folder is not whole are refused. verify is
// shown the state disk read-only, with the wake and the clean bit of the
// record on disk, once. Nothing is removed unless it returns nil and the
// record and both disks are afterwards what they were before. The VM then
// goes as a destroy removes it, which keeps both disks, and finish runs once,
// only when the VM's folder, record and unit are gone. An error after the
// removal began leaves what was removed removed: a second call is refused,
// since the VM has no record.
//
// verify and finish run under the lock: a call either makes to this VM waits
// for itself.
func (h *Host) RemoveStoppedTrial(ctx context.Context, key, statePath, checkoutPath string, wake uint64, verify func(*os.File, uint64, bool) error, finish func() error) error {
	e := h.e
	if verify == nil || finish == nil {
		return stoppedTrialRefusal(key, "no verification or no finish was given")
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
	before, err := h.stoppedTrialEvidence(ctx, key, statePath, checkoutPath, wake)
	if err != nil {
		return err
	}
	if err = visitState(before.rec, verify); err != nil {
		return fmt.Errorf("vm runtime: stopped trial of VM %s: verify it before its removal: %w", key, err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// Another process on the same data directory holds none of these locks.
	now, err := h.stoppedTrialEvidence(ctx, key, statePath, checkoutPath, wake)
	if err != nil {
		return err
	}
	if !before.same(now) {
		return stoppedTrialRefusal(key, "its record or one of its disks changed during the verification")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = e.destroyLocked(ctx, key, nil); err != nil {
		return err
	}
	for _, path := range []string{e.dir(key), e.recordPath(key)} {
		if _, err = os.Lstat(path); err == nil {
			return stoppedTrialRefusal(key, "%s is left after its removal", path)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("vm runtime: stopped trial of VM %s: %w", key, err)
		}
	}
	if err = h.stoppedTrialDown(ctx, key); err != nil {
		return err
	}
	if err = finish(); err != nil {
		return fmt.Errorf("vm runtime: stopped trial of VM %s: finish after its removal: %w", key, err)
	}
	return nil
}

// trialEvidence is what a removal rests on: the record as its file
// holds it and each disk as its path names it.
type trialEvidence struct {
	rec             *record
	raw             []byte
	state, checkout fs.FileInfo
}

// stoppedTrialEvidence reads key's evidence, refused unless its VM is whole,
// stopped at wake on exactly these two disks, and down in no frozen slice.
func (h *Host) stoppedTrialEvidence(ctx context.Context, key, statePath, checkoutPath string, wake uint64) (*trialEvidence, error) {
	e := h.e
	raw, err := os.ReadFile(e.recordPath(key))
	if err != nil {
		return nil, fmt.Errorf("vm runtime: stopped trial of VM %s: read its record: %w", key, err)
	}
	rec, err := h.stoppedTrialRecord(key, statePath, checkoutPath, wake)
	if err != nil {
		return nil, err
	}
	// A destroy cut short leaves the folder with no record, or neither.
	if info, statErr := os.Lstat(e.dir(key)); statErr != nil || !info.IsDir() {
		return nil, stoppedTrialRefusal(key, "it has no folder: %w", errors.Join(statErr, fs.ErrNotExist))
	}
	if info, statErr := os.Lstat(e.path(key, recordFile)); statErr != nil || !info.Mode().IsRegular() {
		return nil, stoppedTrialRefusal(key, "its folder holds no record: %w", errors.Join(statErr, fs.ErrNotExist))
	}
	if h.groupFrozen(key) {
		return nil, stoppedTrialRefusal(key, "%w", ErrGroupFrozen)
	}
	if err = h.stoppedTrialDown(ctx, key); err != nil {
		return nil, err
	}
	ev := &trialEvidence{rec: rec, raw: raw}
	if ev.state, err = os.Lstat(statePath); err == nil {
		ev.checkout, err = os.Lstat(checkoutPath)
	}
	if err != nil {
		return nil, fmt.Errorf("vm runtime: stopped trial of VM %s: %w", key, err)
	}
	if os.SameFile(ev.state, ev.checkout) {
		return nil, stoppedTrialRefusal(key, "its state disk and its checkout disk are one file")
	}
	return ev, nil
}

// same reports whether now holds the record and the disks ev holds, with no
// write to either disk since.
func (ev *trialEvidence) same(now *trialEvidence) bool {
	disk := func(a, b fs.FileInfo) bool {
		return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
	}
	return bytes.Equal(ev.raw, now.raw) && disk(ev.state, now.state) && disk(ev.checkout, now.checkout)
}
