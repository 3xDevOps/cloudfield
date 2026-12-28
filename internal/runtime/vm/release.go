package vm

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// ErrReleaseBegun is every failure of a removal Release or FinishRelease
// has begun: part of the VM may be gone, and only FinishRelease with the
// same mark goes on with it.
var ErrReleaseBegun = errors.New("vm runtime: a VM's removal has begun")

// releaseFile, in a VM's directory, holds the mark of the removal that has
// begun there. It is written whole before the record goes, and the
// directory is renamed to releasedDir before anything in it is removed.
const releaseFile = "releasing"

// releasedPrefix starts the name of a directory a removal took. No VM's
// key starts with a dot, so none is read as a VM's.
const releasedPrefix = ".released-"

// releasedDir is where key's directory is from the time the removal of
// mark takes it until the last of it is gone, beside the VMs' directories.
// The name holds the mark through that removal, whatever is left inside,
// and leaves key's own name to a VM made since.
func (e *engine) releasedDir(key, mark string) string {
	h := e.place(key)
	return filepath.Join(h.root, releasedPrefix+h.name+"-"+mark)
}

// taken reports whether a removal, under any mark, holds a directory it
// took from key. A mark holds no dash, so another key's is not read as
// key's.
func (e *engine) taken(key string) (bool, error) {
	h := e.place(key)
	entries, err := os.ReadDir(h.root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("vm runtime: VM %s: %w", key, err)
	}
	for _, entry := range entries {
		if mark, ok := strings.CutPrefix(entry.Name(), releasedPrefix+h.name+"-"); ok && markPattern.MatchString(mark) {
			return true, nil
		}
	}
	return false, nil
}

// markPattern is a mark as a file's whole content: no caller's mark is a
// path, and none is empty.
var markPattern = regexp.MustCompile(`^[0-9a-f]{16,128}$`)

// ValidMark reports whether mark is one Release and FinishRelease take.
func ValidMark(mark string) bool { return markPattern.MatchString(mark) }

// newInstance is a name no other VM has.
func newInstance() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("vm runtime: name a VM: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// Held is a VM as Release reads it, with the VM's lock held.
type Held struct {
	// Instance names this one VM and the disks it has outside its
	// directory, and is the same each time the VM is read. No VM made
	// later has it, whatever key it is made under, and neither has this VM
	// once one of those disks is another file.
	Instance string
	Booted   bool
	// Stopped says the record holds a guest that exited and no saved one.
	Stopped bool
	// Wake is the wake count the record's file holds, and 0 where it
	// holds none.
	Wake uint64
	// State is the VM's state disk, open to read until decide returns,
	// and nil where it has none.
	State *os.File
	// Checkouts is the key of every checkout the VM has on a disk of its
	// own, each once.
	Checkouts []string
}

// Release removes key's VM whole, once decide has let it: the record, then
// the VM's directory. It holds the VM's lock from before it reads anything
// until gone, which it calls last, has returned. It starts, stops, thaws
// and kills nothing.
//
// A key with no VM, which is runtime.ErrNotFound, a VM that is half made,
// one whose unit is up, one that shares a checkout from this machine, one
// that was not made on disks of its own and a record or disk it cannot
// read are errors that change nothing, before decide is asked. decide is asked once, and answers the mark of
// the removal; its error, or a mark that is not one, is returned wrapped
// and changes nothing. From then every error wraps ErrReleaseBegun, and so
// does a Release that finds a removal already begun, which asks nothing.
//
// Once the mark is in the VM's directory, and will be there after a power
// loss, the VM never runs again and marked is called, before anything is
// removed.
func (h *Host) Release(ctx context.Context, key string, decide func(Held) (mark string, err error), marked, gone func() error) error {
	return h.e.release(ctx, key, decide, marked, gone)
}

// FinishRelease goes on with the removal of key's VM that a Release began
// with mark, and then calls gone, with the VM's lock held throughout.
// Whatever is at key that does not hold exactly mark is another VM, or one
// whose removal never began: it is an error and is left as it is. So is a
// VM made at key since the removal took its directory, which the finish
// of that removal leaves whole.
//
// Where it finds what holds mark it calls marked before it removes
// anything. With nothing at key and nothing any removal took from it, it
// calls gone alone: nothing here tells a VM that this removal took from
// one that never was, so gone answers an error unless its caller's own
// record says the mark was once in place.
func (h *Host) FinishRelease(ctx context.Context, key, mark string, marked, gone func() error) error {
	return h.e.finishRelease(ctx, key, mark, marked, gone)
}

func (e *engine) release(ctx context.Context, key string, decide func(Held) (string, error), marked, gone func() error) error {
	if err := checkKey(key); err != nil {
		return err
	}
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err = os.Stat(e.dir(key)); errors.Is(err, fs.ErrNotExist) {
		left, readErr := e.taken(key)
		if readErr != nil {
			return readErr
		}
		if left {
			return fmt.Errorf("%w: VM %s", ErrReleaseBegun, key)
		}
		return fmt.Errorf("vm runtime: VM %q: %w", key, runtime.ErrNotFound)
	} else if err != nil {
		return fmt.Errorf("vm runtime: VM %s: %w", key, err)
	}
	if _, err = os.Lstat(e.path(key, releaseFile)); err == nil {
		return fmt.Errorf("%w: VM %s", ErrReleaseBegun, key)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("vm runtime: VM %s: %w", key, err)
	}
	if e.quarantining(key) {
		return fmt.Errorf("vm runtime: VM %s is being quarantined and is kept", key)
	}
	up, err := e.running(ctx, key)
	if err != nil {
		return err
	}
	if up {
		return fmt.Errorf("vm runtime: VM %s is running", key)
	}
	raw, err := os.ReadFile(e.recordPath(key))
	if err != nil {
		return fmt.Errorf("vm runtime: read VM %q: %w", key, err)
	}
	rec, err := decodeRecord(key, raw)
	if err != nil {
		return err
	}
	// decodeRecord gives a booted VM with no stored count a count of 1.
	var stored struct {
		WakeCount uint64 `json:"wake_count"`
	}
	if err = json.Unmarshal(raw, &stored); err != nil {
		return fmt.Errorf("vm runtime: decode VM %q: %w", key, err)
	}
	switch {
	case len(rec.Checkouts) > 0:
		return fmt.Errorf("vm runtime: VM %s shares a checkout from this machine", key)
	case rec.Instance == "":
		return fmt.Errorf("vm runtime: VM %s was not made on disks of its own", key)
	}
	held := Held{Booted: rec.Booted, Stopped: rec.Exited && !rec.Saved, Wake: stored.WakeCount}
	outside := []string{rec.State.Path}
	for _, c := range rec.CheckoutDisks {
		held.Checkouts = append(held.Checkouts, c.Checkout.Key)
		outside = append(outside, c.Disk.Path)
	}
	if held.Instance, err = instanceOf(rec.Instance, outside); err != nil {
		return fmt.Errorf("vm runtime: VM %s: %w", key, err)
	}
	if rec.State.Path != "" {
		info, statErr := os.Lstat(rec.State.Path)
		if statErr != nil {
			return fmt.Errorf("vm runtime: VM %s: state disk: %w", key, statErr)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("vm runtime: VM %s: state disk is not a regular file", key)
		}
		if held.State, err = os.OpenFile(rec.State.Path, os.O_RDONLY|unix.O_NOFOLLOW, 0); err != nil {
			return fmt.Errorf("vm runtime: VM %s: state disk: %w", key, err)
		}
		defer func() { _ = held.State.Close() }()
	}
	mark, err := decide(held)
	if err == nil && !markPattern.MatchString(mark) {
		err = errors.New("the removal has no mark")
	}
	if err != nil {
		return fmt.Errorf("vm runtime: VM %s is kept: %w", key, err)
	}
	begun, err := e.beginRelease(key, mark)
	if err == nil {
		err = marked()
	}
	if err == nil {
		err = e.removeReleased(ctx, key, mark, rec)
	}
	if err == nil {
		err = gone()
	}
	if err != nil && begun {
		return fmt.Errorf("%w: VM %s: %w", ErrReleaseBegun, key, err)
	}
	return err
}

// instanceOf is Held.Instance for a VM made as made whose disks outside
// its directory are the files at paths: an empty path is no disk.
func instanceOf(made string, paths []string) (string, error) {
	named := fmt.Appendf(nil, "%q", made)
	for _, path := range paths {
		if path == "" {
			continue
		}
		var st unix.Stat_t
		if err := unix.Lstat(path, &st); err != nil {
			return "", fmt.Errorf("read a disk: %w", err)
		}
		named = fmt.Appendf(named, " %q %d %d", path, st.Dev, st.Ino)
	}
	sum := sha256.Sum256(named)
	return hex.EncodeToString(sum[:]), nil
}

// beginRelease writes mark to key's releaseFile. begun is false while the
// directory cannot hold the file yet.
func (e *engine) beginRelease(key, mark string) (begun bool, err error) {
	tmp, err := os.CreateTemp(e.dir(key), "."+releaseFile+".*")
	if err != nil {
		return false, fmt.Errorf("vm runtime: begin removing VM %s: %w", key, err)
	}
	_, werr := tmp.WriteString(mark)
	if err = errors.Join(werr, tmp.Sync(), tmp.Close()); err != nil {
		_ = os.Remove(tmp.Name())
		return false, fmt.Errorf("vm runtime: begin removing VM %s: %w", key, err)
	}
	if err = os.Rename(tmp.Name(), e.path(key, releaseFile)); err != nil {
		_ = os.Remove(tmp.Name())
		return false, fmt.Errorf("vm runtime: begin removing VM %s: %w", key, err)
	}
	return true, syncDir(e.dir(key))
}

// removeReleased removes what is left of key's stopped VM, as destroy
// does: the records first, so that a removal cut short leaves no VM that
// starts. rec is nil once the record is gone.
func (e *engine) removeReleased(ctx context.Context, key, mark string, rec *record) error {
	e.stopRelay(key)
	e.stopHelperRelays(key)
	e.forgetHelper(key)
	if err := e.stopUnit(ctx, key); err != nil {
		return err
	}
	if rec != nil {
		e.retireCache(rec)
	}
	for _, path := range []string{e.path(key, recordFile), e.recordPath(key)} {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("vm runtime: remove VM %s: %w", key, err)
		}
	}
	if err := syncDir(filepath.Dir(e.recordPath(key))); err != nil {
		return fmt.Errorf("vm runtime: remove VM %s: %w", key, err)
	}
	released := e.releasedDir(key, mark)
	if err := os.Rename(e.dir(key), released); err != nil {
		return fmt.Errorf("vm runtime: remove VM %s: %w", key, err)
	}
	if err := syncDir(filepath.Dir(released)); err != nil {
		return fmt.Errorf("vm runtime: remove VM %s: %w", key, err)
	}
	e.mu.Lock()
	delete(e.fresh, key)
	delete(e.events, key)
	e.mu.Unlock()
	return e.removeTaken(key, released)
}

// removeTaken removes released, the directory a removal took from key. It
// touches nothing under key's own name, which a VM made since may hold.
func (e *engine) removeTaken(key, released string) error {
	if err := removeAll(released); err != nil {
		return fmt.Errorf("vm runtime: remove VM %s: %w", key, err)
	}
	if err := syncDir(filepath.Dir(released)); err != nil {
		return fmt.Errorf("vm runtime: remove VM %s: %w", key, err)
	}
	if err := e.cfg.Images.Sweep(); err != nil {
		slog.Warn("vm runtime: delete the disks only a removed VM used", "vm", key, "error", err)
	}
	return nil
}

func (e *engine) finishRelease(ctx context.Context, key, mark string, marked, gone func() error) error {
	if err := checkKey(key); err != nil {
		return err
	}
	if !markPattern.MatchString(mark) {
		return fmt.Errorf("vm runtime: VM %s: the removal has no mark", key)
	}
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	released := e.releasedDir(key, mark)
	if _, err = os.Lstat(released); err == nil {
		if err = marked(); err == nil {
			err = e.removeTaken(key, released)
		}
		if err == nil {
			err = gone()
		}
		return begunErr(key, err)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("vm runtime: VM %s: %w", key, err)
	}
	_, err = os.Stat(e.dir(key))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		other, readErr := e.taken(key)
		if readErr != nil {
			return readErr
		}
		if other {
			return fmt.Errorf("vm runtime: VM %s is not the one whose removal began", key)
		}
		return begunErr(key, gone())
	case err != nil:
		return fmt.Errorf("vm runtime: VM %s: %w", key, err)
	}
	began, err := os.ReadFile(e.path(key, releaseFile))
	if err != nil || string(began) != mark {
		return fmt.Errorf("vm runtime: VM %s is not the one whose removal began", key)
	}
	up, err := e.running(ctx, key)
	if err != nil {
		return err
	}
	if up {
		return fmt.Errorf("vm runtime: VM %s is running", key)
	}
	// The record's own file, or none: nothing is read from an older place.
	var rec *record
	if raw, readErr := os.ReadFile(e.recordPath(key)); readErr == nil {
		if rec, err = decodeRecord(key, raw); err != nil {
			rec = nil
		}
	}
	if err = marked(); err == nil {
		err = e.removeReleased(ctx, key, mark, rec)
	}
	if err == nil {
		err = gone()
	}
	return begunErr(key, err)
}

func begunErr(key string, err error) error {
	if err != nil {
		return fmt.Errorf("%w: VM %s: %w", ErrReleaseBegun, key, err)
	}
	return nil
}
