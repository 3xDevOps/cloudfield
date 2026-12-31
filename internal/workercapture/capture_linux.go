package workercapture

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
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
		err = current(ctx, db, run, st.Worker, st.Generation)
	}
	var receipts []artifact.Receipt
	if err == nil {
		c := artifact.Capture{Run: run, Generation: st.Generation, Wake: inv.Wake, At: snapshot.At, Clean: snapshot.Clean}
		receipts, err = save(ctx, db, objects, c, snapshot, images)
	}
	if err == nil {
		err = current(ctx, db, run, st.Worker, st.Generation)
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
func current(ctx context.Context, db *store.DB, run domain.RunID, worker string, generation int64) error {
	r, err := db.GetRun(ctx, run)
	switch {
	case err != nil:
		return fmt.Errorf("read the session: %w", err)
	case r.Machine != worker:
		return errors.New("the session's sandbox is not on the statement's worker")
	case r.VMGeneration != generation:
		return errors.New("the session's sandbox is of another generation")
	case len(r.Extras) != 0:
		return errors.New("the session has more than its own checkout")
	}
	return nil
}

// save commits the state disk and the checkout of c, then builds their
// receipts from what db and objects hold.
func save(ctx context.Context, db *store.DB, objects *artifact.Folder, c artifact.Capture, s Snapshot, images Images) ([]artifact.Receipt, error) {
	point, err := db.CaptureState(ctx, objects, c, s.Dirs, artifact.VerifiedDisk(images.State, s.Inventory.Disk, 0))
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

// VerifyStored checks the kept operation against the current recovery
// references while the caller excludes changes to the session.
func VerifyStored(ctx context.Context, db *store.DB, objects *artifact.Folder, op workerrelease.Operation) error {
	q := op.Request
	if db == nil || objects == nil {
		return errors.New("workercapture: missing recovery storage")
	}
	head, park, err := Stored(ctx, db, op)
	if err != nil {
		return err
	}
	inv := workerrelease.Inventory{Worker: q.Worker, Booted: true, Stopped: true, Wake: head.Wake, Disk: head.Disk, Checkouts: []domain.RunID{q.Run}}
	if err := workerrelease.VerifyInventory(op, inv); err != nil {
		return err
	}
	if err := objects.CheckState(ctx, head); err != nil {
		return fmt.Errorf("workercapture: read state: %w", err)
	}
	if err := objects.CheckPark(ctx, park); err != nil {
		return fmt.Errorf("workercapture: read checkout: %w", err)
	}
	return current(ctx, db, q.Run, q.Worker, q.Generation)
}

// Stored requires the same recovery records before sending a release and
// when returning from it. Neither path can substitute an earlier point.
func Stored(ctx context.Context, db *store.DB, op workerrelease.Operation) (artifact.Point, artifact.Park, error) {
	q := op.Request
	points, err := db.StatePoints(ctx, q.Run)
	if err != nil {
		return artifact.Point{}, artifact.Park{}, err
	}
	parks, err := db.SelectedParks(ctx, q.Run)
	if err != nil {
		return artifact.Point{}, artifact.Park{}, err
	}
	park, ok := parks[q.Run]
	if len(points) == 0 || !ok || len(parks) != 1 {
		return artifact.Point{}, artifact.Park{}, errors.New("workercapture: the release's point or its parked checkout is not kept")
	}
	head := points[0]
	if op.Frozen != nil && op.Frozen.Checkout != park.Disk {
		return artifact.Point{}, artifact.Park{}, errors.New("workercapture: the release names a different checkout image")
	}
	if head.Run != q.Run || head.Generation != q.Generation || head.Wake != op.Wake || head.Live ||
		park.Capture != head.Capture || park.Checkout != q.Run || !park.Readable {
		return artifact.Point{}, artifact.Park{}, errors.New("workercapture: the session's newest point and readable parked checkout are not of the released sandbox")
	}
	want := []artifact.Receipt{
		{
			Run: head.Run, Generation: head.Generation, Wake: head.Wake, Kind: "state",
			Manifest: head.Manifest, Size: head.Size, At: head.At, Clean: head.Clean, Disk: head.Disk,
		},
		{
			Run: park.Run, Generation: park.Generation, Wake: park.Wake, Checkout: park.Checkout, Kind: "park",
			Manifest: park.Manifest, Size: park.Size, At: park.At, Clean: park.Clean,
		},
	}
	if !slices.EqualFunc(q.Receipts, want, sameReceipt) {
		return artifact.Point{}, artifact.Park{}, errors.New("workercapture: the kept point and parked checkout are not the ones the release's receipts name")
	}
	return head, park, nil
}

// sameReceipt compares the time as an instant: a stored one comes back
// in another location.
func sameReceipt(a, b artifact.Receipt) bool {
	same := a.At.Equal(b.At)
	a.At = b.At
	return same && a == b
}
