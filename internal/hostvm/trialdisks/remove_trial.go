//go:build kvm && inventorytrial

package trialdisks

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// checkoutRecord is the suffix of the file the git engine keeps beside a
// checkout's folder (internal/gitengine runMetaPath).
const checkoutRecord = ".json"

// RemoveTrial removes what the machine holds for session run of team at
// exactly generation: its checkout with the checkout's disk, its state disk
// with the folder of that generation, and then its binding. The caller holds
// the session's and its VM's locks, and the VM is gone.
//
// expected is what Held answered for that generation when its create was
// admitted. Every path removed is read again from the binding, never taken
// from expected: a binding that is missing, of another team, session,
// generation, create or checkout, one that no longer holds both disks, a
// state folder with anything beside its disk, and a session with a second
// checkout or kept history are refused with nothing removed. The team's repository, the base its checkout disk reads
// through, another team's disks and another generation's state are not
// touched. The binding goes last, once both disks are gone for good, so a
// removal cut short leaves a binding that Held and a second removal refuse.
func (p *Provider) RemoveTrial(ctx context.Context, team teamkey.Key, run string, generation int64, expected Held) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if generation < 1 {
		return fmt.Errorf("trial disks: %d is no generation of session %s of team %s", generation, run, team)
	}
	refuse := func(format string, args ...any) error {
		return fmt.Errorf("trial disks: remove generation %d of session %s of team %s: %w", generation, run, team, fmt.Errorf(format, args...))
	}
	rec, root, err := p.load(team, run)
	if err != nil {
		return err
	}
	held, err := p.Held(team, run, generation)
	if err != nil {
		return err
	}
	key := checkoutKey(team, run)
	if rec.CheckoutKey != key || held.Checkout.Key != key {
		return refuse("its binding is of checkout %q, not %q", rec.CheckoutKey, key)
	}
	if held.Create == "" || held != expected {
		return refuse("it holds %+v, not the %+v its create was admitted with", held, expected)
	}
	checkouts, checkout := filepath.Join(root, "checkouts"), checkoutPath(root, key)
	for _, disk := range []string{held.CheckoutDisk, held.StateDisk} {
		if info, statErr := os.Lstat(disk); statErr != nil || !info.Mode().IsRegular() {
			return refuse("%s is not a disk it holds: %w", disk, errors.Join(statErr, fs.ErrNotExist))
		}
	}
	// The checkout's folder goes whole with the git engine; the state's is
	// removed only empty, so it must hold the state disk alone.
	if info, statErr := os.Lstat(held.StateDir); statErr != nil || !info.IsDir() {
		return refuse("%s is not its state folder: %w", held.StateDir, errors.Join(statErr, fs.ErrNotExist))
	}
	if inState, readErr := os.ReadDir(held.StateDir); readErr != nil || len(inState) != 1 {
		return refuse("%s does not hold its state disk alone: %w", held.StateDir, errors.Join(readErr, fs.ErrExist))
	}
	// A checkout of a further repository, or history the git engine keeps
	// of this one, is named by the key and would outlive it or go with it.
	entries, err := os.ReadDir(checkouts)
	if err != nil {
		return refuse("%w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name != key && name != key+checkoutRecord && (strings.HasPrefix(name, key+"-") || strings.HasPrefix(name, key+".")) {
			return refuse("%s is kept beside its one checkout", filepath.Join(checkouts, name))
		}
	}
	g, _, err := p.git(team)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}

	if err = g.DiscardRunCheckout(ctx, domain.RunID(key)); err != nil {
		return refuse("%w", err)
	}
	if _, ok, checkoutErr := g.VMCheckout(domain.RunID(key), int(rec.UID), int(rec.GID)); checkoutErr != nil || ok {
		return refuse("its checkout is left after its removal: %w", errors.Join(checkoutErr, fs.ErrExist))
	}
	if err = os.Remove(held.StateDisk); err != nil {
		return refuse("%w", err)
	}
	if err = os.Remove(held.StateDir); err != nil {
		return refuse("%w", err)
	}
	for _, path := range []string{checkout, checkout + checkoutRecord, held.CheckoutDisk, held.StateDisk, held.StateDir} {
		if _, err = os.Lstat(path); err == nil {
			return refuse("%s is left after its removal", path)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return refuse("%w", err)
		}
	}
	if err = errors.Join(syncTrialDir(checkouts), syncTrialDir(filepath.Dir(held.StateDir))); err != nil {
		return refuse("%w", err)
	}
	binding := recordPath(root, run)
	if err = os.Remove(binding); err != nil {
		return refuse("%w", err)
	}
	if err = syncTrialDir(filepath.Dir(binding)); err != nil {
		return refuse("%w", err)
	}
	return nil
}

// syncTrialDir makes a removal in dir survive a power loss.
func syncTrialDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
