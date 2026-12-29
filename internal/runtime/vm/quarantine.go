package vm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// quarantineFile, in a VM's directory, holds the claim of the quarantine
// that has begun there: its ID, a space, and Held.Instance of the VM. It
// is written whole before the directory moves, and moves with it.
const quarantineFile = "quarantine"

// quarantineDir, in a team's folder beside its VMs' folder, holds one
// folder per quarantine, named by its ID. The VM's directory is "vm" in
// it.
const quarantineDir = "quarantine"

// ErrQuarantineRefused is every refusal of a Quarantine that changed
// nothing and found nothing a quarantine left: no claim in the VM's
// directory and no directory moved under its ID. An error that does not
// wrap it may come from a quarantine that has begun.
var ErrQuarantineRefused = errors.New("vm runtime: the quarantine changed nothing")

var quarantinePattern = regexp.MustCompile(`^held-[0-9a-f]{32}$`)

// ValidQuarantine reports whether id is one Quarantine takes.
func ValidQuarantine(id string) bool { return quarantinePattern.MatchString(id) }

// Quarantine moves the directory of key's stopped VM, whole, to
// <team's folder>/quarantine/<id>/vm, and then removes the record the
// server reads for it, a copy of which is in the moved directory. It holds
// the VM's lock from before it reads anything until it returns. It starts,
// stops, thaws and kills nothing and removes no disk: the disks the VM has
// outside its directory stay where they are.
//
// A VM of no team, a key with no VM, which is runtime.ErrNotFound, a VM
// whose unit is up, frozen or cannot be read, one that is being started,
// is half made, has not exited, is saved, has a frozen session, shares a
// checkout from this machine, was not made on disks of its own or whose
// removal has begun, and a quarantine folder that is a link or on another
// filesystem, are errors that change nothing, before bind is asked.
//
// bind is asked once, with the lock held and nothing changed, for the
// Held.Instance of the VM: its error is returned wrapped and changes
// nothing. Every error until then, with no claim found, wraps
// ErrQuarantineRefused: what bind itself changed is its caller's to tell. Then the claim is written into the VM's directory, and from
// then the VM never runs again and neither Release nor Destroy removes it.
//
// Asked again with the same id, it goes on: with the VM still at key it
// reads the VM again, and the VM must be the instance the claim names;
// with the directory moved it reads the claim there, asks bind for the
// instance it names and removes the record only when it is the moved
// VM's. A directory both at key and moved is an error and neither is
// touched, and so is one at neither.
func (h *Host) Quarantine(ctx context.Context, key, id string, bind func(instance string) error) error {
	return h.e.quarantine(ctx, key, id, bind, true)
}

// QuarantineMoved goes on with the quarantine id of key's VM only where it
// is proven to have moved the VM: with the VM's lock held, the VM's
// directory is in the quarantine and none is under the key, the claim
// there is id's, the VM's unit can be read and is not up, and bind takes
// the instance the claim names. Then it removes the record the server
// reads for key, as Quarantine asked again does. Anything else is an error
// that changes nothing: it begins no quarantine, writes no claim and moves
// no directory.
func (h *Host) QuarantineMoved(ctx context.Context, key, id string, bind func(instance string) error) error {
	return h.e.quarantine(ctx, key, id, bind, false)
}

// quarantine is Quarantine and, where begin is false, QuarantineMoved.
func (e *engine) quarantine(ctx context.Context, key, id string, bind func(string) error, begin bool) error {
	if err := checkKey(key); err != nil {
		return fmt.Errorf("%w: %w", ErrQuarantineRefused, err)
	}
	p := e.place(key)
	if p.team == "" {
		return fmt.Errorf("%w: VM %s is no team's: only a team's VM is quarantined", ErrQuarantineRefused, key)
	}
	if !quarantinePattern.MatchString(id) {
		return fmt.Errorf("%w: VM %s: the quarantine has no ID", ErrQuarantineRefused, key)
	}
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	into := filepath.Join(filepath.Dir(p.root), quarantineDir, id)
	moved := filepath.Join(into, "vm")
	if err = unlinked(filepath.Dir(p.root), p.root); err != nil {
		return fmt.Errorf("vm runtime: VM %s: %w", key, err)
	}
	for _, dir := range []string{filepath.Dir(into), into} {
		if _, err = folder(dir); err != nil {
			return fmt.Errorf("vm runtime: VM %s: %w", key, err)
		}
	}
	here, err := folder(e.dir(key))
	if err != nil {
		return fmt.Errorf("vm runtime: VM %s: %w", key, err)
	}
	there, err := folder(moved)
	if err != nil {
		return fmt.Errorf("vm runtime: VM %s: %w", key, err)
	}
	switch {
	case here && there:
		return fmt.Errorf("vm runtime: VM %s: the quarantine %s holds a VM, and another is under the key", key, id)
	case there && !begin:
		up, stateErr := e.running(ctx, key)
		if stateErr != nil {
			return fmt.Errorf("vm runtime: VM %s: %w", key, stateErr)
		}
		if up {
			return fmt.Errorf("vm runtime: VM %s: its unit is up", key)
		}
		return e.quarantined(key, id, moved, bind)
	case there:
		return e.quarantined(key, id, moved, bind)
	case !begin:
		return fmt.Errorf("vm runtime: VM %s: the quarantine %s has not moved it", key, id)
	case !here:
		return fmt.Errorf("%w: VM %q: %w", ErrQuarantineRefused, key, runtime.ErrNotFound)
	}

	began, err := quarantineClaim(e.dir(key))
	if err != nil {
		return fmt.Errorf("vm runtime: VM %s: %w", key, err)
	}
	// Nothing is changed before bind has answered: with no claim found,
	// a refusal until then left nothing.
	kept := func(why error) error {
		if began == "" {
			return fmt.Errorf("%w: %w", ErrQuarantineRefused, why)
		}
		return why
	}
	up, err := e.running(ctx, key)
	if err != nil {
		return kept(err)
	}
	if up || e.frozen(key) || e.flag(e.booting, key) || e.flag(e.capture, key) || e.flag(e.captured, key) {
		return kept(fmt.Errorf("vm runtime: VM %s is running, frozen or being started", key))
	}
	rec, held, err := e.held(key)
	if err != nil {
		return kept(err)
	}
	if held.State != nil {
		_ = held.State.Close()
	}
	claim := id + " " + held.Instance
	switch {
	case !held.Stopped:
		return kept(fmt.Errorf("vm runtime: VM %s has not stopped", key))
	case rec.Frozen:
		return kept(fmt.Errorf("vm runtime: VM %s: its session is frozen", key))
	case began != "" && began != claim:
		return fmt.Errorf("vm runtime: VM %s is not the one this quarantine began on", key)
	}
	if err = e.cfg.Teams.oneFilesystem(e.cfg.DataDir, into); err != nil {
		return kept(err)
	}
	if err = bind(held.Instance); err != nil {
		return kept(fmt.Errorf("vm runtime: VM %s is kept: %w", key, err))
	}
	if began == "" {
		// The VM's unit could write the copy in its directory: the moved
		// directory holds the record the server read.
		raw, readErr := os.ReadFile(e.recordPath(key))
		if readErr != nil {
			return fmt.Errorf("vm runtime: read VM %q: %w", key, readErr)
		}
		if err = writeFileAtomic(p.root, e.path(key, recordFile), raw); err != nil {
			return err
		}
		if err = writeFileAtomic(p.root, e.path(key, quarantineFile), []byte(claim)); err != nil {
			return err
		}
		if err = syncDir(e.dir(key)); err != nil {
			return fmt.Errorf("vm runtime: quarantine VM %s: %w", key, err)
		}
	}
	for _, dir := range []string{filepath.Dir(into), into} {
		if err = os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("vm runtime: quarantine VM %s: %w", key, err)
		}
		if err = errors.Join(unlinked(dir), syncDir(filepath.Dir(dir))); err != nil {
			return fmt.Errorf("vm runtime: quarantine VM %s: %w", key, err)
		}
	}
	if err = unix.Renameat2(unix.AT_FDCWD, e.dir(key), unix.AT_FDCWD, moved, unix.RENAME_NOREPLACE); err != nil {
		return fmt.Errorf("vm runtime: quarantine VM %s: move %s to %s: %w", key, e.dir(key), moved, err)
	}
	if err = errors.Join(syncDir(into), syncDir(p.root)); err != nil {
		return fmt.Errorf("vm runtime: quarantine VM %s: %w", key, err)
	}
	e.stopRelay(key)
	e.stopHelperRelays(key)
	e.forgetHelper(key)
	e.mu.Lock()
	delete(e.fresh, key)
	delete(e.events, key)
	e.mu.Unlock()
	return e.forgetQuarantined(key, moved)
}

// quarantined goes on with a quarantine whose directory is at moved, with
// none at key: the claim there must be id's.
func (e *engine) quarantined(key, id, moved string, bind func(string) error) error {
	claim, err := quarantineClaim(moved)
	if err != nil {
		return fmt.Errorf("vm runtime: VM %s: %w", key, err)
	}
	claimed, instance, ok := strings.Cut(claim, " ")
	if !ok || claimed != id || instance == "" {
		return fmt.Errorf("vm runtime: VM %s: %s does not hold the claim of the quarantine %s", key, moved, id)
	}
	if err = bind(instance); err != nil {
		return fmt.Errorf("vm runtime: VM %s: %w", key, err)
	}
	return e.forgetQuarantined(key, moved)
}

// forgetQuarantined removes the record the server reads for key, whose
// directory is at moved: only the record that directory holds a copy of.
func (e *engine) forgetQuarantined(key, moved string) error {
	raw, err := os.ReadFile(e.recordPath(key))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("vm runtime: read VM %q: %w", key, err)
	}
	copied, err := os.ReadFile(filepath.Join(moved, recordFile))
	if err != nil {
		return fmt.Errorf("vm runtime: read the quarantined VM %q: %w", key, err)
	}
	if !bytes.Equal(raw, copied) {
		return fmt.Errorf("vm runtime: VM %s: the record under its key is not the quarantined VM's", key)
	}
	if err = os.Remove(e.recordPath(key)); err != nil {
		return fmt.Errorf("vm runtime: quarantine VM %s: %w", key, err)
	}
	if err = syncDir(filepath.Dir(e.recordPath(key))); err != nil {
		return fmt.Errorf("vm runtime: quarantine VM %s: %w", key, err)
	}
	return nil
}

// Only a team's VM can be quarantined. Keep it held if its claim cannot be checked.
func (e *engine) quarantining(key string) bool {
	if e.place(key).team == "" {
		return false
	}
	_, err := os.Lstat(e.path(key, quarantineFile))
	return !errors.Is(err, fs.ErrNotExist)
}

// folder reports whether path is a directory. A link or a file there is
// an error.
func folder(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("%s is not a folder", path)
	}
	return true, nil
}

// quarantineClaim is the claim dir's quarantineFile holds, and empty where
// it has none. A link or anything but a file there is an error.
func quarantineClaim(dir string) (string, error) {
	f, err := os.OpenFile(filepath.Join(dir, quarantineFile), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", f.Name())
	}
	claim, err := io.ReadAll(io.LimitReader(f, 256))
	if err != nil {
		return "", err
	}
	if len(claim) == 0 {
		return "", fmt.Errorf("%s is empty", f.Name())
	}
	return string(claim), nil
}

// Running reads whether key's VM runs, as Quarantine reads it before it
// moves one, with the VM's lock held, and changes nothing. It never
// waits: a VM whose lock is held is starting, stopping, saving, restoring
// or being moved, and is an error.
//
// True is a VM whose unit is up or frozen, or that boots or commits for
// capture. False is only a VM read whole whose unit is not up and whose
// record holds a guest that exited and no saved one. Anything else is an
// error and says neither: a key with no VM, which is runtime.ErrNotFound,
// a unit or a record that cannot be read, and a VM that is saved or has
// not exited.
func (h *Host) Running(ctx context.Context, key string) (bool, error) {
	e := h.e
	if err := checkKey(key); err != nil {
		return false, err
	}
	l := e.keyLock(key)
	select {
	case l <- struct{}{}:
	default:
		return false, fmt.Errorf("vm runtime: VM %s is starting, stopping, saving, restoring or being moved", key)
	}
	defer func() { <-l }()
	up, err := e.running(ctx, key)
	if err != nil {
		return false, fmt.Errorf("vm runtime: VM %s: %w", key, err)
	}
	if up || e.frozen(key) || e.flag(e.booting, key) || e.flag(e.capture, key) || e.flag(e.captured, key) {
		return true, nil
	}
	_, held, err := e.held(key)
	if err != nil {
		return false, err
	}
	if held.State != nil {
		_ = held.State.Close()
	}
	if !held.Stopped {
		return false, fmt.Errorf("vm runtime: VM %s has not stopped", key)
	}
	return false, nil
}
