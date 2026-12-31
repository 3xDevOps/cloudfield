package workerpoint

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercapture"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// Stored is what storing one stopped sandbox whole, and asking its worker
// to remove it, takes beside the session. Only Approve is optional.
type Stored struct {
	// ID tells the operation from every other. The controller chooses it
	// once for the sandbox, keeps it, and gives it again on every retry.
	ID string
	// Admitted is what the controller kept of the sandbox's create.
	Admitted workercapture.Admitted
	// At is the capture time, chosen once by the caller and given again
	// on every retry: it is never taken from a point here. A caller that
	// read this stopped sandbox for a point just before (Points.Stopped)
	// gives that point's At, so that the release stores the same disk as
	// the same point; with another time the disk is stored a second time,
	// in the place of the older good point.
	At time.Time
	// Wake is the wake of the sandbox at which the controller's work on
	// the session's checkout was done, from the controller's own records
	// of that work. A sandbox at another wake is not stored or removed.
	Wake uint64
	// Readable says, from the controller's own records, whether a guest
	// could read the checkout.
	Readable bool
	DB       *store.DB
	Objects  *artifact.Folder
	// Kept keeps the operation and the worker's confirmation.
	Kept *workerrelease.Deliveries
	// Send carries the operation on the link the caller authenticated,
	// whose epoch is the session's.
	Send workerrelease.Send
	// Approve is set only for a release from a paused guest. It commits
	// the work staged at that wake and returns the operation digest its
	// durable decision names. On retry it rechecks that decision.
	Approve Approval
}

type Approval func(context.Context, workerrelease.Operation, artifact.Point, artifact.Park) (artifact.Digest, error)

// Release stores s's stopped sandbox, state disk and checkout, and has its
// worker remove it: it returns the worker's confirmation once r.Kept
// holds it. The session is held throughout.
//
// A release says the session's work on its checkout was done at r.Wake: a
// sandbox at that wake that exited, and that its worker keeps up for that
// work, is powered off by the worker before it is read, and a sandbox at
// another wake is refused. The worker's export is read once, with
// workercapture.Capture, while the worker keeps the sandbox stopped. Only after the export has returned,
// and the worker has given up the session's turn, is the operation kept
// and sent: the worker reads the sandbox again for it and refuses one
// that woke or changed since.
//
// Unless Approve is set, a release without a kept operation needs the session's
// newest kept point to be of this generation and of r.Wake, the wake its
// worker held when that point was read. It is read with the session held,
// before the worker is reached. A retry checks both committed
// references and their bytes again before sending the kept operation.
//
// A non-nil error means the sandbox may still be on the worker. The same
// call again, with the same ID and At, stores nothing twice. Once the
// operation is kept the sandbox may be gone and is not read again: the
// kept operation is sent again, and nothing else, until its confirmation
// is stored. An operation the worker refuses stays refused under its ID;
// a sandbox that changed is stored again under a new ID and a new At.
func (p Points) Release(ctx context.Context, s Session, r Stored) (workerrelease.Confirmation, error) {
	none := workerrelease.Confirmation{}
	if err := p.usable(); err != nil {
		return none, err
	}
	st := r.Admitted.Statement
	switch {
	case r.ID == "" || r.At.IsZero() || r.Wake == 0 || r.DB == nil || r.Objects == nil || r.Kept == nil || r.Send == nil:
		return none, errors.New("workerpoint: incomplete release")
	case st.Worker != s.Worker || st.Team != s.Team || domain.RunID(st.Session) != s.Run || st.Generation != s.Generation || st.CreateID != s.CreateID:
		return none, errors.New("workerpoint: the create kept for the release is not the session's sandbox")
	}
	release, err := p.Hold(ctx, s.Run)
	if err != nil {
		return none, fmt.Errorf("workerpoint: hold session %s: %w", s.Run, err)
	}
	defer release()

	confirmation, kept, err := r.resume(ctx, s)
	if kept || err != nil {
		return confirmation, err
	}

	// A release that keeps no operation yet is of the sandbox the
	// session's newest point was read from: the worker held that wake when
	// the point was taken, and the caller says its work was done at it.
	// The point says nothing of that work, which only the caller knows.
	kind := fleetsession.ExportParked
	if r.Approve != nil {
		// The VM powers off under the export lock. Both images come
		// from that one read, after the guest staged the Git work.
		kind = fleetsession.ExportQuiesced
	} else {
		points, readErr := p.Records.StatePoints(ctx, s.Run)
		if readErr != nil {
			return none, fmt.Errorf("workerpoint: read the points of session %s: %w", s.Run, readErr)
		}
		if len(points) == 0 || points[0].Run != s.Run || points[0].Generation != s.Generation || points[0].Wake != r.Wake {
			return none, errors.New("workerpoint: the session's newest point is not of the wake its checkout's work was done at")
		}
	}

	worker, err := p.Reach(ctx, s.Worker)
	if err != nil {
		return none, fmt.Errorf("workerpoint: reach worker %s: %w", s.Worker, err)
	}
	var (
		answered  bool
		request   workerrelease.Request
		inventory workerrelease.Inventory
	)
	op := workerrelease.Operation{ID: r.ID, Epoch: s.Epoch, Wake: r.Wake}
	req := fleetsession.ExportRequest{Run: s.Run, Generation: s.Generation, CreateID: s.CreateID, Epoch: s.Epoch, Kind: kind, Finish: r.Wake}
	err = worker.Export(ctx, req, func(e fleetsession.Export) error {
		if answered {
			return errors.New("workerpoint: the worker answered an export twice")
		}
		answered = true
		snapshot, images, refusal := p.parked(s, e, r.At, r.Readable, kind)
		if refusal != nil {
			return refusal
		}
		if e.Inventory.Wake != r.Wake {
			return errors.New("workerpoint: the sandbox is not at the wake its checkout's work was done at")
		}
		var captureErr error
		request, captureErr = workercapture.Capture(ctx, r.DB, r.Objects, r.Admitted, snapshot, images)
		if r.Approve != nil {
			op.Frozen = &workerrelease.Frozen{Instance: e.Instance, Checkout: e.CheckoutDigest}
		}
		inventory = e.Inventory
		return captureErr
	})
	if err == nil && !answered {
		err = errors.New("workerpoint: the worker answered no export")
	}
	if err != nil {
		return none, err
	}
	op.Request = request
	op.InventoryDigest, err = op.BindInventory(inventory)
	if err != nil {
		return none, fmt.Errorf("workerpoint: %w", err)
	}
	return r.Kept.Deliver(ctx, op, inventory, r.sendVerified)
}

// Resume goes on with the release kept under r.ID, where one is kept, and
// reads nothing of the sandbox: its worker may have removed it and may
// keep no record of its create, so r.Admitted is not read and s is made
// from what the controller stored alone. DB and Objects are required to
// check a kept operation. It answers false, with nothing
// sent, where no operation is kept under the ID. The session is held
// throughout.
func (p Points) Resume(ctx context.Context, s Session, r Stored) (workerrelease.Confirmation, bool, error) {
	none := workerrelease.Confirmation{}
	if err := p.usable(); err != nil {
		return none, false, err
	}
	if r.ID == "" || r.Wake == 0 || r.Kept == nil || r.Send == nil || s.CreateID == "" {
		return none, false, errors.New("workerpoint: incomplete release")
	}
	release, err := p.Hold(ctx, s.Run)
	if err != nil {
		return none, false, fmt.Errorf("workerpoint: hold session %s: %w", s.Run, err)
	}
	defer release()
	return r.resume(ctx, s)
}

// resume sends again the operation kept under r.ID and answers its
// confirmation once r.Kept holds it. It answers false, with nothing
// sent, only where no operation is kept under the ID.
func (r Stored) resume(ctx context.Context, s Session) (workerrelease.Confirmation, bool, error) {
	none := workerrelease.Confirmation{}
	// An operation kept under the ID is sent again only as this session's
	// own, of the wake this release names: it is checked before the link
	// carries it, and a confirmed one before its confirmation is answered.
	mine := func(op workerrelease.Operation) bool {
		q := op.Request
		if (op.Frozen != nil) != (r.Approve != nil) || op.Frozen != nil && (op.Epoch != s.Epoch || len(q.Receipts) == 0 || !q.Receipts[0].At.Equal(r.At)) {
			return false
		}
		return op.Wake == r.Wake && q.Run == s.Run && q.Generation == s.Generation && q.Worker == s.Worker && q.Team == s.Team && q.CreateID == s.CreateID
	}
	other := errors.New("workerpoint: the operation kept under this ID is of another sandbox or another wake")
	asked := false
	kept, confirmation, err := r.Kept.Resume(ctx, r.ID, func(sendCtx context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error) {
		asked = true
		if !mine(op) {
			return workerrelease.Confirmation{}, other
		}
		return r.sendVerified(sendCtx, op)
	})
	switch {
	case err == nil && !mine(kept):
		return none, true, other
	case err == nil:
		if !asked {
			if err = workercapture.VerifyStored(ctx, r.DB, r.Objects, kept); err != nil {
				return none, true, err
			}
		}
		return confirmation, true, nil
	// Only an ID that keeps no operation is answered as not kept: an
	// error of the link, whatever it wraps, is the kept operation's.
	case asked || !errors.Is(err, fs.ErrNotExist):
		return none, true, err
	}
	return none, false, nil
}

func (r Stored) sendVerified(ctx context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error) {
	if err := workercapture.VerifyStored(ctx, r.DB, r.Objects, op); err != nil {
		return workerrelease.Confirmation{}, err
	}
	if op.Frozen != nil {
		if err := r.authorize(ctx, op); err != nil {
			return workerrelease.Confirmation{}, err
		}
	}
	return r.Send(ctx, op)
}

func (r Stored) authorize(ctx context.Context, op workerrelease.Operation) error {
	want, err := workerrelease.OperationDigest(op)
	if err != nil {
		return err
	}
	point, park, err := workercapture.Stored(ctx, r.DB, op)
	if err != nil {
		return err
	}
	if r.Approve == nil || !point.At.Equal(r.At) {
		return errors.New("workerpoint: no matching stopped release")
	}
	got, err := r.Approve(ctx, op, point, park)
	if err != nil {
		return err
	}
	if current, digestErr := workerrelease.OperationDigest(op); digestErr != nil || current != want || got != want {
		return errors.New("workerpoint: the decision does not cover this release")
	}
	receipts, err := r.DB.CapturedWork(ctx, point.Run)
	if err != nil {
		return err
	}
	if len(receipts) != 3 {
		return errors.New("workerpoint: missing checkout work or state receipt")
	}
	for _, receipt := range receipts {
		if !receipt.At.Equal(point.At) || receipt.Kind == "state" && receipt.Manifest != point.Manifest {
			return errors.New("workerpoint: work and state are not of one capture")
		}
	}
	if err = artifact.VerifyDelete(point.Run, point.Generation, point.Wake, point.Disk, []domain.RunID{point.Run}, receipts); err != nil {
		return err
	}
	return workercapture.VerifyStored(ctx, r.DB, r.Objects, op)
}
