package gitengine

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// vmFlatDisks is the part of the VM image store that writes a checkout
// disk as one raw image and makes a checkout disk of such an image.
type vmFlatDisks interface {
	FlattenCheckoutDisk(ctx context.Context, path, base, dst string) (digest string, size int64, err error)
	RestoreCheckoutDisk(ctx context.Context, raw, digest, path string) (base string, err error)
}

// FlatDisk is a checkout disk written as one raw image: the SHA-256 of all
// its bytes and its size.
type FlatDisk struct {
	Path, Digest string
	Size         int64
}

// ErrVMRunning refuses work on a checkout disk whose VM may be using it.
var ErrVMRunning = errors.New("the VM may be running")

// stoppedVMCheckout returns the disk of key's checkout in a VM, its record
// and the store that flattens it, only while that VM is known not to run.
// The caller holds key's snapshot lock.
func (e *Engine) stoppedVMCheckout(ctx context.Context, key domain.RunID) (string, runMeta, vmFlatDisks, error) {
	meta, flat, err := e.flatVMCheckout(key)
	if err != nil {
		return "", runMeta{}, nil, err
	}
	if _, err = e.vmGit(ctx, key); !errors.Is(err, guest.ErrVMNotRunning) {
		return "", runMeta{}, nil, fmt.Errorf("gitengine: the VM of session %s is not known to be stopped: %w", key, errors.Join(ErrVMRunning, err))
	}
	checkout, err := e.existingCheckoutPath(key)
	if err != nil {
		return "", runMeta{}, nil, err
	}
	return filepath.Join(checkout, vmCheckoutDisk), meta, flat, nil
}

// flatVMCheckout returns the record of key's checkout and the store that
// flattens its disk, whether or not its VM runs.
func (e *Engine) flatVMCheckout(key domain.RunID) (runMeta, vmFlatDisks, error) {
	meta, err := e.readRunMeta(key)
	if err != nil {
		return runMeta{}, nil, err
	}
	if !meta.VM {
		return runMeta{}, nil, fmt.Errorf("gitengine: the checkout of session %s is not on a VM's disk", key)
	}
	if e.cfg.VM == nil {
		return runMeta{}, nil, fmt.Errorf("gitengine: session %s has its checkout in a VM, and this server runs no VMs", key)
	}
	flat, ok := e.cfg.VM.Disks.(vmFlatDisks)
	if !ok {
		return runMeta{}, nil, fmt.Errorf("gitengine: session %s: this server's disk store does not flatten checkout disks", key)
	}
	return meta, flat, nil
}

// CanFlattenVMCheckout reports what would make FlattenVMCheckout refuse
// key's checkout once its VM stops. A caller checks it before stopping
// the VM for a park.
func (e *Engine) CanFlattenVMCheckout(key domain.RunID) error {
	meta, _, err := e.flatVMCheckout(key)
	if err != nil {
		return err
	}
	if _, err = e.existingCheckoutPath(key); err != nil {
		return err
	}
	if meta.DiskBase == "" {
		return errNoDiskBase(key)
	}
	return nil
}

// ErrDiskBaseUnrecorded marks an older disk whose base cannot be inferred
// after creation. Retrying the same park cannot make it eligible.
var ErrDiskBaseUnrecorded = errors.New("was not recorded when the disk was made")

func errNoDiskBase(key domain.RunID) error {
	return fmt.Errorf("gitengine: the base of session %s's checkout disk %w", key, ErrDiskBaseUnrecorded)
}

// FlattenVMCheckout writes the disk of key's checkout in a VM to dst as
// one raw image, read over the base the server recorded when it created
// the disk; a disk made before that was recorded is refused. It needs the
// VM known to be stopped, and the caller keeps it from starting meanwhile.
// The checkout's disk and base are only read, and nothing is deleted.
func (e *Engine) FlattenVMCheckout(ctx context.Context, key domain.RunID, dst string) (FlatDisk, error) {
	lock := e.snapshotLock(key)
	lock.Lock()
	defer lock.Unlock()
	disk, meta, flat, err := e.stoppedVMCheckout(ctx, key)
	if err != nil {
		return FlatDisk{}, err
	}
	if meta.DiskBase == "" {
		return FlatDisk{}, errNoDiskBase(key)
	}
	digest, size, err := flat.FlattenCheckoutDisk(ctx, disk, meta.DiskBase, dst)
	if err != nil {
		return FlatDisk{}, fmt.Errorf("gitengine: checkout disk of session %s: %w", key, err)
	}
	return FlatDisk{Path: dst, Digest: digest, Size: size}, nil
}

// RestoreVMCheckoutDisk makes the disk of key's checkout in a VM from the
// raw image raw, whose SHA-256 must be digest, and records the disk's new
// base. The checkout's directory must be there and hold no disk, and the
// VM must be known to be stopped. raw is only read. resetAfter and agent
// are ReopenRunCheckout's: the image holds the git settings a confined
// sandbox could write, so the disk's next boot replaces them as it does
// those of a checkout the reopen kept.
func (e *Engine) RestoreVMCheckoutDisk(ctx context.Context, key domain.RunID, raw, digest, resetAfter, agent string) error {
	lock := e.snapshotLock(key)
	lock.Lock()
	defer lock.Unlock()
	disk, meta, flat, err := e.stoppedVMCheckout(ctx, key)
	if err != nil {
		return err
	}
	// A restored disk already has its branch, index and local refs. A boot
	// must not install the branch tip or an earlier carry over them, even
	// if the server stops just after the overlay becomes visible.
	reset := resetAfter != "" && meta.ResetAfter != resetAfter
	if meta.Head != "" || reset {
		meta.Head, meta.Cut, meta.Advance = "", "", false
		if reset {
			if err = e.planVMReset(ctx, key, &meta, meta.Origin, resetAfter, agent); err != nil {
				return err
			}
		}
		if err = e.writeRunMeta(key, meta); err != nil {
			return err
		}
	}
	if meta.DiskBase, err = flat.RestoreCheckoutDisk(ctx, raw, digest, disk); err != nil {
		return fmt.Errorf("gitengine: checkout disk of session %s: %w", key, err)
	}
	return e.writeRunMeta(key, meta)
}

// RemoveParkedCheckouts removes only the disks named by the controller's
// verified receipts. A directory scan never adds a disk to this list.
func (e *Engine) RemoveParkedCheckouts(ctx context.Context, run domain.RunID, keys []domain.RunID) error {
	for _, key := range keys {
		if vmOf(key) != run {
			return errors.New("gitengine: parked disk belongs to another session")
		}
		if _, err := e.existingCheckoutPath(key); errors.Is(err, ErrCheckoutNotFound) {
			continue
		} else if err != nil {
			return err
		}
		if _, _, _, err := e.stoppedVMCheckout(ctx, key); err != nil {
			return err
		}
	}
	for _, key := range keys {
		if _, err := e.existingCheckoutPath(key); err == nil {
			if err = e.removeRunCheckout(ctx, key, false); err != nil {
				return err
			}
		} else if !errors.Is(err, ErrCheckoutNotFound) {
			return err
		}
		if err := e.forgetKeptMarks(key); err != nil {
			return err
		}
	}
	return nil
}
