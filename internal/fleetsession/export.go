package fleetsession

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// ExportKind is which copy of a session's disks an export reads.
type ExportKind int

const (
	// ExportLive is a clone of the state disk of a running VM, taken
	// after its guest was asked to write out its data.
	ExportLive ExportKind = iota + 1
	// ExportFrozen is a clone of the state disk of a running VM whose
	// session a pause froze, taken once its guest wrote out its data.
	ExportFrozen
	// ExportStopped is the state disk of a stopped VM.
	ExportStopped
	// ExportParked is the state disk of a stopped VM and the session's
	// own checkout, its only one, as one flattened image.
	ExportParked
	// ExportQuiesced finishes a paused session without running its
	// writers again and reads the same disks as ExportParked.
	ExportQuiesced
)

// ExportRequest names the one VM a controller asks this machine to read.
// Nothing in it says who asks: the team and the controller are the
// link's.
type ExportRequest struct {
	Run        domain.RunID
	Generation int64
	// CreateID is the ID of the create statement the generation was
	// first admitted with.
	CreateID string
	// Epoch is the controller epoch of the link the request came on.
	Epoch int64
	Kind  ExportKind
	// Finish, when not zero, is the wake of the VM at which its
	// controller's work on the session's checkout was done. It is
	// required for ExportQuiesced, which powers off a paused VM. For
	// ExportStopped and ExportParked a VM at exactly that wake that
	// exited, and whose unit stays up for that work, is then powered off
	// before it is read; a VM at another wake is refused, and so is a
	// request of another kind with it.
	Finish uint64
}

// Export is what this machine read of the VM, of its own readings alone.
// It gives its controller no leave to remove anything.
type Export struct {
	Kind ExportKind
	// Inventory is the machine's inventory of the VM as a release makes
	// it. Its Disk is the digest of all of State, and its Wake the wake
	// the VM's record stores.
	Inventory workerrelease.Inventory
	// Instance names the one VM that was read.
	Instance string
	// Clean says the stopped guest powered off with every write it made
	// on its disks.
	Clean bool
	// StateName and StateTarget are the one directory the state disk
	// holds, as this machine is configured: the name a controller gives
	// it, and where it appears in a VM.
	StateName, StateTarget string
	// Size is the length of State, the whole raw state image.
	Size  int64
	State io.Reader
	// Known, where it is set, tells the worker's end before State is read
	// which blocks of the disk are kept already, by digest and in order,
	// and how one is read: those are not sent. State is the whole disk
	// either way. The zero digest is a block that is not kept.
	Known func(blocks []artifact.Digest, read func(artifact.Digest) ([]byte, error))
	// Checkout is the session's checkout as one flattened image of
	// CheckoutSize bytes with digest CheckoutDigest, for ExportParked
	// and ExportQuiesced.
	Checkout       io.Reader
	CheckoutSize   int64
	CheckoutDigest artifact.Digest
}

// Flattener is the machine's disks as an export reads them
// (*workerdisks.Provider).
type Flattener interface {
	// State is the one directory every state disk holds: the name a
	// controller gives it, and where it appears in its VM.
	State() (name, target string)
	// FlattenCheckout writes the checkout bound for exactly that create
	// to dst as one raw image. Its caller keeps the VM stopped.
	FlattenCheckout(ctx context.Context, team teamkey.Key, run string, generation int64, create, dst string) (gitengine.FlatDisk, error)
}

// Exports reads a controller's VM disks for the worker's export stream.
type Exports struct {
	r       *Residents
	disks   Flattener
	scratch string
}

// Exports reads VMs for r's controllers on this machine, whose disks are
// disks. A flattened checkout is written under scratch, a directory only
// this machine's own service reads, and removed before the export
// returns.
func (r *Residents) Exports(disks Flattener, scratch string) (*Exports, error) {
	if disks == nil || !filepath.IsAbs(scratch) {
		return nil, errors.New("fleet sessions: an export needs the machine's disks and a scratch directory")
	}
	return &Exports{r: r, disks: disks, scratch: scratch}, nil
}

// BindFrozenRelease lets this worker check a parked image again under
// the VM's removal lock, using the disks that produced the export.
func (x *Exports) BindFrozenRelease() {
	x.r.mu.Lock()
	defer x.r.mu.Unlock()
	x.r.frozen = x
}

// errUnexported stands for the machine's own reason, which names its
// paths.
var errUnexported = errors.New("this machine could not read the session's VM for an export")

// ErrExportRefused is every refusal of a request that names no VM the
// link's controller may have read in the way it asks.
var ErrExportRefused = errors.New("fleet sessions: export refused")

// Export has take read the VM that req names, for the controller of ctx's
// link, and returns take's error. It removes nothing, writes nothing a
// release reads and moves no wake: the inventory a later release makes of
// a stopped VM is the one take was given.
//
// The team, the controller and the epoch are the link's, and req must be
// of that epoch. The export waits the turn the session's creates and
// releases take and keeps it until take has returned, so the session has
// no other VM made and none removed meanwhile. The checks' record must be
// of req's generation and create.
//
// For ExportStopped and ExportParked the machine holds its lock of the VM
// from before it reads it until take has returned: the VM must have
// booted, be stopped and have a stored wake and a state disk, and for
// ExportParked the session's own checkout and no other. With req.Finish a
// VM that exited at exactly that wake, with its unit still up, is powered
// off under that lock first, once the checks' record was read again
// there, and is read only once its unit is down; without it such a VM is
// not read. For ExportLive
// and ExportFrozen the lock is held while the clone is taken and not
// while take reads it; the clone never changes. take is asked at most
// once and calls nothing of this machine.
func (x *Exports) Export(ctx context.Context, req ExportRequest, take func(Export) error) error {
	r := x.r
	l, err := r.sessions.link(ctx)
	if err != nil {
		return refused(err)
	}
	run := string(req.Run)
	kind, sandbox := vmkind.WorkerSandbox(run)
	switch {
	case sandbox && (kind != vmkind.Terminal || req.Kind != ExportFrozen && req.Kind != ExportStopped):
		return ErrExportRefused
	case take == nil || req.Generation < 1 || req.CreateID == "" || req.Kind < ExportLive || req.Kind > ExportQuiesced:
		return fmt.Errorf("%w: the request names no generation, create or kind of export", ErrExportRefused)
	case req.Finish != 0 && req.Kind < ExportStopped:
		return fmt.Errorf("%w: only a stopped VM is finished for its export", ErrExportRefused)
	case req.Epoch != l.Epoch:
		return fmt.Errorf("%w: the request is of epoch %d, and this link of %d", ErrExportRefused, req.Epoch, l.Epoch)
	}
	leave, err := r.turn(ctx, l.Team.String()+"/"+run)
	if err != nil {
		return err
	}
	defer leave()
	if err = x.recorded(l, req); err != nil {
		return err
	}
	if req.Kind == ExportLive || req.Kind == ExportFrozen {
		return x.clone(ctx, l, req, take)
	}
	var answer error
	visit := func(e hostvm.Exported) error {
		answer = x.stopped(ctx, l, req, e, take)
		return nil
	}
	if req.Kind == ExportQuiesced {
		r.mu.Lock()
		enabled := r.frozen == x
		r.mu.Unlock()
		if !enabled || req.Finish == 0 {
			return ErrExportRefused
		}
		err = r.teams.ExportQuiesced(ctx, run, req.Generation, req.Finish, func(e hostvm.Exported) error {
			if len(e.Checkouts) != 1 || e.Checkouts[0] != run {
				return ErrExportRefused
			}
			return x.recorded(l, req)
		}, visit)
	} else if req.Finish == 0 {
		err = r.teams.ExportStopped(ctx, run, req.Generation, visit)
	} else {
		// Read again with the machine's lock of the VM held, before the
		// machine does anything to it.
		err = r.teams.ExportFinished(ctx, run, req.Generation, req.Finish, func(hostvm.Exported) error { return x.recorded(l, req) }, visit)
	}
	if err != nil {
		slog.Warn("fleet sessions: a stopped VM is not exported", "team", l.Team, "session", run, "generation", req.Generation, "error", err)
		return errUnexported
	}
	return answer
}

// recorded is nil while the checks record req's generation and create as
// the VM l's controller made for the session.
func (x *Exports) recorded(l *workercheck.Link, req ExportRequest) error {
	record, err := x.r.sessions.worker.VM(l, string(req.Run))
	switch {
	case errors.Is(err, workercheck.ErrNoSuchSession):
		return fmt.Errorf("%w: no such session", ErrExportRefused)
	case err != nil:
		return refused(err)
	case !x.r.authorizedSandbox(l, record):
		return ErrExportRefused
	case record.Team != l.Team.String() || record.Controller != l.Controller || record.Session != string(req.Run) ||
		record.Generation != req.Generation || record.Grant != req.CreateID || record.Admission.CreateID != req.CreateID:
		return fmt.Errorf("%w: the session's record on this machine is not of the generation and create the request names", ErrExportRefused)
	}
	return nil
}

// stopped gives take the stopped VM the machine holds as e, with the
// machine's lock of that VM held.
func (x *Exports) stopped(ctx context.Context, l *workercheck.Link, req ExportRequest, e hostvm.Exported, take func(Export) error) error {
	// Read again with the lock held, as a release does.
	if err := x.recorded(l, req); err != nil {
		return err
	}
	out, err := x.read(l, req, e)
	if err != nil {
		return err
	}
	inv := out.Inventory
	switch {
	case !inv.Booted || !inv.Stopped || inv.Wake == 0:
		return fmt.Errorf("%w: the VM is not one that booted, is stopped and has a stored wake", ErrExportRefused)
	case req.Kind != ExportStopped && (len(inv.Checkouts) != 1 || inv.Checkouts[0] != req.Run):
		return fmt.Errorf("%w: the VM does not have the session's own checkout alone", ErrExportRefused)
	}
	out.Clean = e.Clean
	if req.Kind == ExportStopped {
		return take(out)
	}
	return x.checkout(ctx, l, req, out, take)
}

// checkout is called with the stopped VM locked for export or removal.
func (x *Exports) checkout(ctx context.Context, l *workercheck.Link, req ExportRequest, out Export, take func(Export) error) error {
	run := string(req.Run)
	dir, err := os.MkdirTemp(x.scratch, "export-")
	if err != nil {
		slog.Warn("fleet sessions: no scratch for a checkout's image", "team", l.Team, "session", run, "error", err)
		return errUnexported
	}
	defer func() { _ = os.RemoveAll(dir) }()
	flat, err := x.disks.FlattenCheckout(ctx, l.Team, run, req.Generation, req.CreateID, filepath.Join(dir, "disk.raw"))
	if err == nil {
		err = out.CheckoutDigest.UnmarshalText([]byte(flat.Digest))
	}
	var image *os.File
	if err == nil {
		image, err = os.Open(flat.Path)
	}
	if err != nil {
		slog.Warn("fleet sessions: a checkout is not flattened", "team", l.Team, "session", run, "generation", req.Generation, "error", err)
		return errUnexported
	}
	defer func() { _ = image.Close() }()
	out.Checkout, out.CheckoutSize = io.NewSectionReader(image, 0, flat.Size), flat.Size
	return take(out)
}

// clone gives take a clone of the state disk of req's running VM.
func (x *Exports) clone(ctx context.Context, l *workercheck.Link, req ExportRequest, take func(Export) error) error {
	run := string(req.Run)
	e, err := x.r.teams.CloneState(ctx, run, req.Generation, req.Kind == ExportFrozen)
	if err != nil {
		slog.Warn("fleet sessions: a running VM's state is not cloned", "team", l.Team, "session", run, "generation", req.Generation, "error", err)
		return errUnexported
	}
	defer func() { _ = e.State.Close() }()
	// The record is the same one while the turn is kept: read again, it
	// says the clone was of the VM the request names.
	if err = x.recorded(l, req); err != nil {
		return err
	}
	out, err := x.read(l, req, e)
	if err != nil {
		return err
	}
	if !out.Inventory.Booted || out.Inventory.Wake == 0 {
		return fmt.Errorf("%w: the VM has no stored wake", ErrExportRefused)
	}
	return take(out)
}

// read is e as this machine's own readings, with all of its state disk
// digested. A VM with no state disk is refused.
func (x *Exports) read(l *workercheck.Link, req ExportRequest, e hostvm.Exported) (Export, error) {
	if e.State == nil || e.Instance == "" {
		return Export{}, fmt.Errorf("%w: the VM has no state disk", ErrExportRefused)
	}
	info, err := e.State.Stat()
	if err != nil || info.Size() <= 0 {
		slog.Warn("fleet sessions: a state disk cannot be read", "team", l.Team, "session", req.Run, "error", err)
		return Export{}, errUnexported
	}
	// The machine's inventory as a release makes it, of the same bytes.
	inv, err := x.r.inventory(e.Held)
	if err != nil {
		slog.Warn("fleet sessions: a state disk cannot be read", "team", l.Team, "session", req.Run, "error", err)
		return Export{}, errUnexported
	}
	out := Export{Kind: req.Kind, Inventory: inv, Instance: e.Instance, Size: info.Size(), State: io.NewSectionReader(e.State, 0, info.Size())}
	if kind, ok := vmkind.WorkerSandbox(string(req.Run)); ok {
		if kind != vmkind.Terminal || len(inv.Checkouts) != 0 || req.Kind == ExportFrozen && !e.Frozen {
			return Export{}, ErrExportRefused
		}
		out.StateName, out.StateTarget = "draft", "/draft"
	} else {
		out.StateName, out.StateTarget = x.disks.State()
	}
	return out, nil
}
