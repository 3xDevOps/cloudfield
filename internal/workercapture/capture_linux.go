package workercapture

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workerrelease"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
)

// parkReason is shown with the saved checkout.
const parkReason = "This checkout was saved when the session's sandbox was stored."

// Admitted is what the controller kept of the create, from before the
// sandbox existed.
type Admitted struct {
	// Statement is the create statement, opened from the envelope the
	// controller signed.
	Statement placementv1.Statement
	// OrderRef is workercheck.Reference of the serve order the statement
	// was made under, taken from the verified envelope.
	OrderRef string
	// Admission is what the worker answered the first create with.
	Admission workercheck.Admission
}

// Snapshot is what the worker says of the sandbox, read once while it
// keeps the sandbox stopped.
type Snapshot struct {
	// Inventory is the worker's own inventory. Its Disk is the digest the
	// whole state image must have.
	Inventory workerrelease.Inventory
	// At is the capture time. The controller chooses it once and gives
	// the same one on every retry, so a retry stores the same records.
	At time.Time
	// Clean says the guest shut down cleanly.
	Clean bool
	// Dirs is the state disk's directories, in the order the guest
	// numbers them.
	Dirs []string
	// Checkout and CheckoutSize are the digest and length of the
	// flattened checkout image.
	Checkout     artifact.Digest
	CheckoutSize int64
	// Readable says a guest could read the checkout.
	Readable bool
}

// Images is the worker's bytes: the raw state disk and the flattened
// checkout. Nothing in a receipt comes from them unchecked.
type Images struct {
	State    io.Reader
	Checkout io.Reader
}

// Capture stores both images in objects, records them in db and returns
// the request that asks the worker to remove the sandbox. The package
// comment says what the caller does before and after.
//
// A non-nil error comes with no request: the worker keeps the sandbox.
// The state disk and the checkout may be stored by then, and a retry with
// the same snapshot and bytes takes them as they are and returns the same
// receipts.
func Capture(ctx context.Context, db *store.DB, objects *artifact.Folder, admitted Admitted, snapshot Snapshot, images Images) (workerrelease.Request, error) {
	st, inv := admitted.Statement, snapshot.Inventory
	run := domain.RunID(st.Session)
	err := bound(admitted, snapshot, images)
	if err == nil && (db == nil || objects == nil) {
		err = errors.New("no database or no artifact folder")
	}
	if err == nil {
		err = current(ctx, db, st)
	}
	var receipts []artifact.Receipt
	if err == nil {
		c := artifact.Capture{Run: run, Generation: st.Generation, Wake: inv.Wake, At: snapshot.At, Clean: snapshot.Clean}
		receipts, err = save(ctx, db, objects, c, snapshot, images)
	}
	if err == nil {
		err = current(ctx, db, st)
	}
	if err == nil {
		err = artifact.VerifyDelete(run, st.Generation, inv.Wake, inv.Disk, inv.Checkouts, receipts)
	}
	if err != nil {
		return workerrelease.Request{}, fmt.Errorf("workercapture: %w", err)
	}
	return workerrelease.Request{
		Worker: st.Worker, Team: st.Team, Controller: st.Controller, CreateID: st.CreateID,
		Run: run, Generation: st.Generation, Admission: admitted.Admission, Receipts: receipts,
	}, nil
}

// bound refuses arguments that do not all name one stopped sandbox
// created under a serve order.
func bound(a Admitted, s Snapshot, images Images) error {
	st, ad, inv := a.Statement, a.Admission, s.Inventory
	switch {
	case st.Under != workercheck.UnderOrder || ad.Under != workercheck.UnderOrder:
		return errors.New("the create is not under a serve order")
	case st.Worker == "" || st.Team == "" || st.Controller == "" || st.Session == "" || st.CreateID == "" ||
		st.Epoch < 1 || st.Seq < 1 || st.Generation < 1:
		return errors.New("the create statement is incomplete")
	case a.OrderRef == "" || ad.GrantID != a.OrderRef || ad.LeaseID != "":
		return errors.New("the admission is not under the statement's order")
	case ad.CreateID != st.CreateID || ad.Epoch != st.Epoch || ad.Seq != st.Seq || ad.CreatedAt.IsZero():
		return errors.New("the admission is not of the statement's create")
	case inv.Worker != st.Worker:
		return errors.New("the inventory is another worker's")
	case !inv.Booted || !inv.Stopped || inv.Wake == 0 || inv.Disk == (artifact.Digest{}):
		return errors.New("the inventory is not of a stopped sandbox that booted and has a state disk")
	case len(inv.Checkouts) != 1 || inv.Checkouts[0] != domain.RunID(st.Session):
		return errors.New("the inventory is not of the session's own checkout alone")
	case s.At.IsZero() || len(s.Dirs) == 0 || s.Checkout == (artifact.Digest{}) || s.CheckoutSize <= 0 ||
		images.State == nil || images.Checkout == nil:
		return errors.New("the capture is incomplete")
	}
	return nil
}

// current refuses unless db holds the statement's session with its
// sandbox on the statement's worker, at the statement's generation.
func current(ctx context.Context, db *store.DB, st placementv1.Statement) error {
	r, err := db.GetRun(ctx, domain.RunID(st.Session))
	switch {
	case err != nil:
		return fmt.Errorf("read the session: %w", err)
	case r.Machine != st.Worker:
		return errors.New("the session's sandbox is not on the statement's worker")
	case r.VMGeneration != st.Generation:
		return errors.New("the session's sandbox is of another generation")
	case len(r.Extras) != 0:
		return errors.New("the session has more than its own checkout")
	}
	return nil
}

// save commits the state disk and the checkout of c, then builds their
// receipts from what db and objects hold.
func save(ctx context.Context, db *store.DB, objects *artifact.Folder, c artifact.Capture, s Snapshot, images Images) ([]artifact.Receipt, error) {
	point, err := db.CaptureState(ctx, objects, c, s.Dirs, &whole{r: images.State, h: sha256.New(), want: s.Inventory.Disk})
	if err != nil {
		return nil, fmt.Errorf("store the state disk: %w", err)
	}
	park, err := db.ParkCheckout(ctx, objects, artifact.Park{
		Point:    artifact.Point{Capture: c, Disk: s.Checkout, Size: s.CheckoutSize},
		Checkout: c.Run, Reason: parkReason, Readable: s.Readable,
	}, images.Checkout)
	if err != nil {
		return nil, fmt.Errorf("store the checkout: %w", err)
	}
	if err = db.SelectParks(ctx, c.Run, c.Generation, c.Wake, []domain.RunID{c.Run}, []artifact.Receipt{park}); err != nil {
		return nil, fmt.Errorf("select the stored checkout: %w", err)
	}

	points, err := db.StatePoints(ctx, c.Run)
	if err != nil {
		return nil, err
	}
	if len(points) == 0 || points[0].Manifest != point.Manifest {
		return nil, errors.New("the state disk is not the session's newest recovery point")
	}
	head := points[0]
	if err = objects.CheckState(ctx, head); err != nil {
		return nil, fmt.Errorf("read the stored state disk: %w", err)
	}
	kept, err := db.ParkedCheckout(ctx, c.Run, c.Run, park.Manifest)
	if err == nil {
		err = objects.Durable(ctx, kept.Manifest)
	}
	if err != nil {
		return nil, fmt.Errorf("read the stored checkout: %w", err)
	}
	return []artifact.Receipt{
		{
			Run: head.Run, Generation: head.Generation, Wake: head.Wake, Kind: "state",
			Manifest: head.Manifest, Size: head.Size, At: head.At, Clean: head.Clean, Disk: head.Disk,
		},
		park,
	}, nil
}

// whole fails the read that ends r unless all of r hashed to want.
// CaptureState commits whatever it reads to the end, and the newest
// point is what the session reopens from, so other bytes must fail
// before that commit, not after it.
//
// CaptureState takes io.ErrUnexpectedEOF as the end of the image and
// drops an error that comes with a full block, so an error of r is
// never returned as that value, and one that comes with bytes is
// returned by the next read.
type whole struct {
	r    io.Reader
	h    hash.Hash
	want artifact.Digest
	err  error
}

func (w *whole) Read(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	n, err := w.r.Read(p)
	_, _ = w.h.Write(p[:n])
	switch {
	case err == nil:
		return n, nil
	case err != io.EOF:
		w.err = fmt.Errorf("the state disk stopped before its end: %w", err)
	case artifact.Digest(w.h.Sum(nil)) != w.want:
		w.err = errors.New("the state disk is not the one in the inventory")
	default:
		return n, io.EOF
	}
	if n > 0 {
		return n, nil
	}
	return 0, w.err
}
