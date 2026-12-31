package workerrelease

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// ErrUnconfirmed is every error Deliver and Confirmed give. The caller
// treats the sandbox as still on the worker, whatever the reason.
var ErrUnconfirmed = errors.New("workerrelease: not confirmed")

const (
	confirmationDomain = "cloudfield/workerrelease/confirmation/v1\x00"
	nameDomain         = "cloudfield/workerrelease/name/v1\x00"
)

// Mark returns nil once everything the controller stored for the sandbox,
// and the operation Deliver has just kept, is on every copy the deployment
// requires before a worker may be asked to remove anything.
type Mark func(ctx context.Context) error

// LocalDisk is the Mark of a deployment whose only required copy is this
// machine's disk. Deliver syncs the operation it keeps, and the
// controller's capture syncs its database and artifact folder, before
// either returns.
func LocalDisk(context.Context) error { return nil }

// Send carries op to the worker on a link the caller authenticated, and
// returns what the worker answered on that same link. An answer from
// anywhere else is an error.
type Send func(ctx context.Context, op Operation) (Confirmation, error)

// Deliveries keeps, on a controller, each operation it sends to a worker
// and the confirmation the worker answered, one pair of files per
// operation id. It covers the one case internal/workercapture stores: a
// stopped sandbox created under a serve order that booted and has a state
// disk and its own checkout and no other.
//
// One process at a time opens a directory.
//
// A confirmation is a record that one operation was carried out. It does
// not permit a removal, a drain, a replacement or a reuse of anything,
// and it says nothing of a sandbox that appears again under the same
// names: that takes a new decision and a new operation.
type Deliveries struct {
	folder
	mark Mark

	mu   sync.Mutex
	busy map[string]chan struct{}
}

// folder keeps records in one directory, each named by a digest of an id
// and never replaced. flush syncs a directory.
type folder struct {
	dir   string
	flush func(dir string) error
}

// OpenDeliveries opens the records in dir, which it creates and syncs
// with every directory above it. A new process opens the same directory
// to find what an earlier one kept.
func OpenDeliveries(dir string, mark Mark) (*Deliveries, error) {
	return openDeliveries(dir, mark, syncDir)
}

// openDeliveries syncs every directory with flush, the way a test sees
// and fails each sync.
func openDeliveries(dir string, mark Mark, flush func(dir string) error) (*Deliveries, error) {
	if mark == nil {
		return nil, errors.New("workerrelease: no durability mark")
	}
	f, err := openFolder(dir, flush)
	if err != nil {
		return nil, err
	}
	return &Deliveries{folder: f, mark: mark, busy: map[string]chan struct{}{}}, nil
}

// openFolder creates dir and syncs it with every directory above it.
func openFolder(dir string, flush func(dir string) error) (folder, error) {
	if dir == "" {
		return folder{}, errors.New("workerrelease: no directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return folder{}, fmt.Errorf("workerrelease: %w", err)
	}
	// A directory's name is kept by its parent. A call that failed earlier
	// may have made any directory of the path and synced none, so nothing
	// here tells a new one from an old one: each is synced, up to the root.
	//
	// The directory is the one the system made: a ".." after a link leaves
	// the link's target, so no name is cleaned away before links resolve.
	if !filepath.IsAbs(dir) {
		wd, err := os.Getwd()
		if err != nil {
			return folder{}, fmt.Errorf("workerrelease: %w", err)
		}
		dir = wd + string(filepath.Separator) + dir
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return folder{}, fmt.Errorf("workerrelease: %w", err)
	}
	for at := dir; ; {
		if err = flush(at); err != nil {
			return folder{}, fmt.Errorf("workerrelease: %w", err)
		}
		parent := filepath.Dir(at)
		if parent == at {
			break
		}
		at = parent
	}
	return folder{dir: dir, flush: flush}, nil
}

// Deliver sends op with send and returns the worker's confirmation once
// it is stored here and read back.
//
// The caller takes op.Request from workercapture.Capture, inventory from
// the snapshot that capture stored, and op.Epoch from the link send uses.
// It keeps its own hold of the session until Deliver returns, so that it
// starts, wakes and stores nothing of it meanwhile. The worker keeps
// nothing for it: the export that capture read has ended before anything
// is sent, and the worker reads the sandbox again for the operation, with
// its own lock held, and refuses one that woke or changed since. Deliver
// authenticates nothing and decides nothing for the worker.
//
// Deliver keeps op before it sends anything and never forgets it: from
// then on the same id is accepted only with an operation equal in every
// field, which is sent again until a confirmation is stored. After that
// nothing is sent and the stored confirmation is returned.
//
// A non-nil error is ErrUnconfirmed: the operation may or may not have
// reached the worker and may or may not have been carried out. Only the
// same operation, delivered again, finds out.
func (d *Deliveries) Deliver(ctx context.Context, op Operation, inventory Inventory, send Send) (Confirmation, error) {
	// A mark or a send may hold the caller's list and change it.
	op.Request.Receipts = slices.Clone(op.Request.Receipts)
	want, intent, result, err := records(op)
	if err == nil {
		err = VerifyInventory(op, inventory)
	}
	if err == nil && send == nil {
		err = errors.New("no way to send")
	}
	if err != nil {
		return Confirmation{}, unconfirmed("the operation is refused", err)
	}
	unlock, err := d.lock(ctx, op.ID)
	if err != nil {
		return Confirmation{}, unconfirmed("wait for the operation's turn", err)
	}
	defer unlock()
	return d.settle(ctx, op, want, intent, result, send)
}

// Resume sends again the operation Deliver kept under id, as Deliver
// does for an operation it has kept, and returns that operation with the
// worker's confirmation. It is for a controller that kept the operation
// and no longer holds what it was made from: the sandbox may be gone from
// the worker by then, and only its answer to the same operation says so.
// The link send uses has the kept operation's epoch. An id nothing was
// kept under is an error that wraps fs.ErrNotExist, and nothing is sent.
func (d *Deliveries) Resume(ctx context.Context, id string, send Send) (Operation, Confirmation, error) {
	if send == nil {
		return Operation{}, Confirmation{}, unconfirmed("the operation is refused", errors.New("no way to send"))
	}
	unlock, err := d.lock(ctx, id)
	if err != nil {
		return Operation{}, Confirmation{}, unconfirmed("wait for the operation's turn", err)
	}
	defer unlock()
	var op Operation
	b, err := os.ReadFile(d.path(id, ".operation"))
	if err == nil {
		op, err = operationOf(b)
	}
	if err == nil && op.ID != id {
		err = errors.New("another record is stored under this id")
	}
	if err != nil {
		return Operation{}, Confirmation{}, unconfirmed("read the stored operation", err)
	}
	want, intent, result, err := records(op)
	if err != nil {
		return Operation{}, Confirmation{}, unconfirmed("read the stored operation", err)
	}
	got, err := d.settle(ctx, op, want, intent, result, send)
	if err != nil {
		return Operation{}, Confirmation{}, err
	}
	return op, got, nil
}

// settle is Deliver for an operation whose turn the caller holds: want,
// intent and result are records(op).
func (d *Deliveries) settle(ctx context.Context, op Operation, want Confirmation, intent, result []byte, send Send) (Confirmation, error) {
	operation, confirmation := d.path(op.ID, ".operation"), d.path(op.ID, ".confirmation")
	done, err := holds(confirmation, result)
	if err == nil && done {
		var kept bool
		if kept, err = holds(operation, intent); err == nil && !kept {
			err = errors.New("no operation is stored")
		}
	}
	if err != nil {
		return Confirmation{}, unconfirmed("read the stored confirmation", err)
	}
	if !done {
		if err = d.keep(operation, intent); err != nil {
			return Confirmation{}, unconfirmed("keep the operation", err)
		}
		if err = d.mark(ctx); err != nil {
			return Confirmation{}, unconfirmed("wait for the durability mark", err)
		}
		got, sendErr := send(ctx, op)
		if sendErr != nil {
			return Confirmation{}, unconfirmed("send the operation", sendErr)
		}
		if got != want {
			return Confirmation{}, unconfirmed("send the operation", errors.New("the answer is not this operation's confirmation"))
		}
	}
	if err = d.keep(confirmation, result); err != nil {
		return Confirmation{}, unconfirmed("keep the confirmation", err)
	}
	return want, nil
}

// Confirmed returns the confirmation stored for op, read from the
// directory now. It sends nothing. It is ErrUnconfirmed for an operation
// that was never delivered here, one still waiting for its answer and one
// that differs in any field from the operation kept under its id.
func (d *Deliveries) Confirmed(op Operation) (Confirmation, error) {
	want, intent, result, err := records(op)
	for _, f := range []struct {
		kind string
		data []byte
	}{{".operation", intent}, {".confirmation", result}} {
		if err != nil {
			break
		}
		var found bool
		if found, err = holds(d.path(op.ID, f.kind), f.data); err == nil && !found {
			err = fmt.Errorf("no %s is stored", f.kind[1:])
		}
	}
	if err == nil {
		// A sync before the reads would not cover a name linked after it.
		err = d.flush(d.dir)
	}
	if err != nil {
		return Confirmation{}, unconfirmed("read the stored confirmation", err)
	}
	return want, nil
}

func unconfirmed(doing string, err error) error {
	return fmt.Errorf("%w: %s: %w", ErrUnconfirmed, doing, err)
}

// records returns the confirmation that answers op and the exact bytes
// kept for op and for that confirmation.
func records(op Operation) (want Confirmation, intent, result []byte, err error) {
	intent, err = operationBytes(op)
	if err != nil {
		return Confirmation{}, nil, nil, err
	}
	want = Confirmation{ID: op.ID, OperationDigest: artifact.Digest(sha256.Sum256(intent))}
	w := binder{b: []byte(confirmationDomain)}
	w.str(want.ID)
	w.digest(want.OperationDigest)
	return want, intent, w.b, nil
}

// VerifyInventory refuses an operation and an inventory that are not of one
// stopped sandbox as workercapture.Capture stores it.
func VerifyInventory(op Operation, inv Inventory) error {
	r := op.Request
	a := r.Admission
	bound, err := op.BindInventory(inv)
	switch {
	case err != nil:
		return err
	case bound != op.InventoryDigest:
		return errors.New("the operation names another inventory")
	case a.Under != workercheck.UnderOrder || !standing(a):
		return errors.New("the sandbox was not created under a serve order")
	case op.Epoch < a.Epoch:
		return errors.New("the link's epoch is before the admission's")
	case r.Worker != inv.Worker || r.Team == "" || r.Controller == "" || r.Run == "" || r.Generation < 1 || r.CreateID != a.CreateID:
		return errors.New("the request is incomplete or for another worker")
	case !inv.Booted || !inv.Stopped || inv.Wake != op.Wake || inv.Disk == (artifact.Digest{}):
		return errors.New("the inventory is not of a stopped sandbox that booted and has a state disk")
	case len(inv.Checkouts) != 1 || inv.Checkouts[0] != r.Run:
		return errors.New("the inventory is not of the session's own checkout alone")
	case len(r.Receipts) != 2:
		return errors.New("the receipts are not one of the state disk and one of the checkout")
	}
	return artifact.VerifyDelete(r.Run, r.Generation, inv.Wake, inv.Disk, inv.Checkouts, r.Receipts)
}

// lock waits until no other call in this process works on id.
func (d *Deliveries) lock(ctx context.Context, id string) (unlock func(), err error) {
	for {
		d.mu.Lock()
		other, held := d.busy[id]
		if !held {
			mine := make(chan struct{})
			d.busy[id] = mine
			d.mu.Unlock()
			return func() {
				d.mu.Lock()
				delete(d.busy, id)
				d.mu.Unlock()
				close(mine)
			}, nil
		}
		d.mu.Unlock()
		select {
		case <-other:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// path names a record by a digest of id, so no id chooses a file name.
func (d folder) path(id, kind string) string {
	sum := sha256.Sum256([]byte(nameDomain + id))
	return filepath.Join(d.dir, hex.EncodeToString(sum[:])+kind)
}

// keep returns nil once path holds exactly data, on disk with its name,
// as read back after the sync. It never replaces what path already holds.
func (d folder) keep(path string, data []byte) error {
	found, err := holds(path, data)
	if err == nil && !found {
		err = d.create(path, data)
	}
	if err == nil {
		err = d.flush(d.dir)
	}
	if err == nil {
		if found, err = holds(path, data); err == nil && !found {
			err = errors.New("the record is gone")
		}
	}
	return err
}

// create writes data to a synced file and gives it the name path unless
// something has that name already.
func (d folder) create(path string, data []byte) error {
	f, err := os.CreateTemp(d.dir, ".new-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = os.Link(f.Name(), path); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

// holds reports whether path is there. It is an error for path to hold
// anything but data: another operation or confirmation under the same id,
// or a damaged record.
func holds(path string, data []byte) (bool, error) {
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, err
	case !bytes.Equal(b, data):
		return false, errors.New("another record is stored under this id")
	}
	return true, nil
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
