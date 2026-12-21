package fleetsession

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workerrelease"
)

// held is what the machine holds of one session VM, read with the engine's
// lock of the VM held.
type held struct {
	// Instance names this one VM and its disks. It is fixed when the VM
	// is made: no VM made later, under the same session and generation
	// or any other, has it.
	Instance string
	Booted   bool
	// Stopped says the VM's unit is down and its record is of a VM that
	// exited, whole and not saved.
	Stopped bool
	// Wake is the wake count the VM's record stores, and zero where it
	// stores none.
	Wake uint64
	// State is the state disk, open to read from its start, and nil
	// where the VM has none.
	State *os.File
	// Checkouts is the session of every checkout disk the VM has, each
	// once.
	Checkouts []string
}

// remover removes a stopped session VM of ctx's link's team with its
// disks, its egress list and the machine's record of its generation.
type remover interface {
	// Release calls decide once, with the engine's lock of the VM of run
	// at generation held. Where decide returns no error it writes mark
	// into the VM's own folder and then removes the VM. It holds the lock
	// from before it reads the VM until the VM is gone. It changes
	// nothing where it fails before decide or decide fails.
	Release(ctx context.Context, run string, generation int64, decide func(held) (mark string, err error)) error
	// Finish removes what a removal left of the VM it marked with mark.
	// It is nil once nothing is left and the machine holds its own
	// record that the removal marked mark was carried out. A whole VM
	// with no mark, anything with another mark, and nothing at all with
	// no such record are errors that change nothing.
	Finish(ctx context.Context, run string, generation int64, mark string) error
}

// BindRemovals has the machine take a release, whose decisions and
// removals kept holds. Without it every release is refused.
func (r *Residents) BindRemovals(kept *workerrelease.Removals) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.removals = kept
}

// errUnreleased stands for the machine's own reason, which names its
// paths.
var errUnreleased = errors.New("this machine did not release the session's VM, which it still accounts for")

// Release removes the stopped VM that op names, for the controller of
// ctx's link, and returns the confirmation that answers op once this
// machine has kept it. It is not a Host call, and nothing carries one to
// it yet.
//
// Nothing in op says who asks. The team, the controller and the epoch are
// the link's, the worker is this machine's own ID, and op must name all
// four as they are. The release waits the turn the session's creates
// take. The machine then holds its lock of the VM from before it reads it
// until it is gone. With that lock held the checks' record is read again
// and must be as it was, the state disk is digested, and the inventory is
// made of this machine's own readings alone. It must be the inventory and
// the wake op names, and workerrelease.Verify must pass on it: a VM that
// never booted, one that is not stopped, one with no stored wake, no
// state disk or no checkout, and one whose receipts do not cover all it
// has, is refused. The decision is kept, with the machine's own name of
// that one VM, before anything is removed, and the machine marks the VM
// with the operation's digest before it removes any of it.
//
// The removal is kept once the machine holds no VM of the session. Only
// then do the checks retire the generation, which they go on counting
// until then, and they keep its place among the session's generations.
//
// A non-nil error means the VM is still accounted for here: the
// controller asks again with the same operation. An operation whose
// decision was kept and whose VM is still whole is checked again in
// full, and goes on only for the VM the decision names. What a removal
// left is removed only where the machine marked it with this operation,
// and a VM that is gone counts as removed only where the machine's own
// record says this operation's removal took it. One whose removal was
// kept removes nothing: where the checks still record the generation as
// it was created, they retire it, and the kept confirmation is answered. A
// session that has another generation by then, or a VM on this machine
// again, is answered an error and left alone.
func (r *Residents) Release(ctx context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error) {
	none := workerrelease.Confirmation{}
	l, err := r.sessions.link(ctx)
	if err != nil {
		return none, refused(err)
	}
	r.mu.Lock()
	kept, machine := r.removals, r.machine
	r.mu.Unlock()
	if kept == nil || machine == nil {
		return none, errors.New("this machine takes no release of a VM from a team's controller yet")
	}
	req := op.Request
	run := string(req.Run)
	digest, err := workerrelease.OperationDigest(op)
	switch {
	case err != nil:
		return none, err
	case req.Team != l.Team.String() || req.Controller != l.Controller:
		return none, fmt.Errorf("%w: the operation is not of this link's team and controller", workerrelease.ErrRefused)
	case op.Epoch != l.Epoch:
		return none, fmt.Errorf("%w: the operation is of epoch %d, and this link of %d", workerrelease.ErrRefused, op.Epoch, l.Epoch)
	case req.Worker != r.sessions.worker.Name():
		return none, fmt.Errorf("%w: the operation is for another worker", workerrelease.ErrRefused)
	}
	want, mark := workerrelease.Confirmation{ID: op.ID, OperationDigest: digest}, hex.EncodeToString(digest[:])

	leave, err := r.turn(ctx, l.Team.String()+"/"+run)
	if err != nil {
		return none, err
	}
	defer leave()

	_, removed, err := kept.Confirmed(op)
	if err != nil {
		slog.Warn("fleet sessions: a release's records cannot be read", "team", l.Team, "session", run, "error", err)
		return none, errUnreleased
	}
	if removed {
		if err = r.retire(ctx, l, req); err != nil {
			return none, err
		}
		return want, nil
	}

	record, err := r.sessions.worker.VM(l, run)
	switch {
	case errors.Is(err, workercheck.ErrNoSuchSession):
		return none, fmt.Errorf("%w: no such session", workerrelease.ErrRefused)
	case err != nil:
		return none, refused(err)
	case !created(record, req):
		return none, fmt.Errorf("%w: the session's record on this machine is not of the create the operation names", workerrelease.ErrRefused)
	}
	var refusal error
	err = machine.Release(ctx, run, req.Generation, func(h held) (string, error) {
		refusal = r.decide(ctx, l, kept, record, op, h)
		return mark, refusal
	})
	if refusal != nil {
		return none, refusal
	}
	if err != nil {
		// What the machine could not read as a whole VM may be what a
		// removal left. It is removed only under a kept decision of this
		// operation, and the machine removes only what it marked with it.
		_, decided, readErr := kept.Decided(op)
		if readErr != nil || !decided {
			slog.Warn("fleet sessions: a VM is not released", "team", l.Team, "session", run, "generation", req.Generation, "error", errors.Join(err, readErr))
			return none, errUnreleased
		}
		if finishErr := machine.Finish(ctx, run, req.Generation, mark); finishErr != nil {
			err = errors.Join(err, finishErr)
		} else {
			err = nil
		}
	}
	if err == nil {
		var made int64
		if made, err = r.teams.Made(ctx, run); err == nil && made != 0 {
			err = fmt.Errorf("the machine holds a VM of generation %d", made)
		}
	}
	if err == nil {
		_, err = kept.Removed(op)
	}
	if err != nil {
		slog.Warn("fleet sessions: a release did not finish", "team", l.Team, "session", run, "generation", req.Generation, "error", err)
		return none, errUnreleased
	}
	if err = r.retire(ctx, l, req); err != nil {
		return none, err
	}
	return want, nil
}

// decide is nil once the decision to carry out op on the VM the machine
// holds as h is kept, with the machine's lock of that VM held. record is
// the checks' record read before the lock was taken.
func (r *Residents) decide(ctx context.Context, l *workercheck.Link, kept *workerrelease.Removals, record workercheck.VMRecord, op workerrelease.Operation, h held) error {
	now, err := r.sessions.worker.VM(l, record.Session)
	if err != nil || now != record {
		return fmt.Errorf("%w: the session's record changed on its controller's link", workerrelease.ErrRefused)
	}
	inventory := workerrelease.Inventory{Worker: r.sessions.worker.Name(), Booted: h.Booted, Stopped: h.Stopped, Wake: h.Wake}
	for _, c := range h.Checkouts {
		inventory.Checkouts = append(inventory.Checkouts, domain.RunID(c))
	}
	if h.State != nil {
		sum := sha256.New()
		if _, err = io.Copy(sum, h.State); err != nil {
			slog.Warn("fleet sessions: a state disk cannot be read", "team", l.Team, "session", record.Session, "error", err)
			return errUnreleased
		}
		inventory.Disk = artifact.Digest(sum.Sum(nil))
	}
	bound, err := workerrelease.InventoryDigest(inventory)
	switch {
	case err != nil:
		return err
	case h.Instance == "":
		return errUnreleased
	case bound != op.InventoryDigest || h.Wake != op.Wake:
		return fmt.Errorf("%w: the operation names another inventory or wake than this machine holds", workerrelease.ErrRefused)
	}
	if err = workerrelease.Verify(now, op.Request, inventory); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// A decision kept for this operation is of one VM: another under the
	// same names is not taken in its place.
	if err = kept.Decide(op, h.Instance); err != nil {
		slog.Warn("fleet sessions: a release's decision cannot be kept", "team", l.Team, "session", record.Session, "error", err)
		return errUnreleased
	}
	return nil
}

// retire has the checks forget the generation req names once its removal
// is kept, where they still record it as req's create made it. It removes
// nothing. A session the checks hold no record of is left as it is; one
// with another generation or another create, and one the machine holds a
// VM of, is an error.
func (r *Residents) retire(ctx context.Context, l *workercheck.Link, req workerrelease.Request) error {
	run := string(req.Run)
	record, err := r.sessions.worker.VM(l, run)
	retired := errors.Is(err, workercheck.ErrNoSuchSession)
	switch {
	case err != nil && !retired:
		return refused(err)
	case !retired && !created(record, req):
		return errors.New("the session has another record on this machine than the one the operation removed")
	}
	made, err := r.teams.Made(ctx, run)
	if err != nil {
		return errUnread
	}
	if made != 0 {
		return errors.New("the session has a VM on this machine again, which no kept removal is of")
	}
	if retired {
		return nil
	}
	if err = r.sessions.worker.Destroy(l, run, req.Generation); err != nil {
		slog.Warn("fleet sessions: the checks did not retire a released generation", "team", l.Team, "session", run, "generation", req.Generation, "error", err)
		return errUnreleased
	}
	return nil
}

// created reports whether record is of the team, controller, session,
// generation, create and first admission req names.
func created(record workercheck.VMRecord, req workerrelease.Request) bool {
	a, b := record.Admission, req.Admission
	same := a.CreatedAt.Equal(b.CreatedAt.Time)
	a.CreatedAt = b.CreatedAt
	return same && a == b && a.CreateID != "" && record.Grant == req.CreateID && a.CreateID == req.CreateID &&
		record.Team == req.Team && record.Controller == req.Controller && record.Session == string(req.Run) &&
		req.Generation > 0 && record.Generation == req.Generation
}
