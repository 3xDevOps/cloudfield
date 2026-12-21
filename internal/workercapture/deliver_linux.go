package workercapture

import (
	"context"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/workerrelease"
)

// Delivery is how one stored sandbox's request reaches its worker.
type Delivery struct {
	// ID tells the operation from every other. The controller chooses it
	// once for the sandbox and keeps it with the snapshot.
	ID string
	// Epoch is the controller epoch of the link Send uses.
	Epoch int64
	// Records keeps the operation and the worker's confirmation.
	Records *workerrelease.Deliveries
	// Send carries the operation on the authenticated link.
	Send workerrelease.Send
}

// Deliver stores the sandbox as Capture does, then sends the request
// Capture returned as one operation and returns the worker's confirmation
// once d.Records holds it.
//
// A non-nil error means the sandbox may still be on the worker. Before
// d.Records kept the operation, the same call again stores nothing twice
// and sends the same operation. Once it is kept, the worker may have
// removed the sandbox, and its images cannot be read again: only
// d.Records.Resume with d.ID finds out, and d.Records.Confirmed reads the
// confirmation back.
func Deliver(ctx context.Context, db *store.DB, objects *artifact.Folder, admitted Admitted, snapshot Snapshot, images Images, d Delivery) (workerrelease.Confirmation, error) {
	if d.Records == nil {
		return workerrelease.Confirmation{}, errors.New("workercapture: nothing keeps the delivery")
	}
	request, err := Capture(ctx, db, objects, admitted, snapshot, images)
	if err != nil {
		return workerrelease.Confirmation{}, err
	}
	bound, err := workerrelease.InventoryDigest(snapshot.Inventory)
	if err != nil {
		return workerrelease.Confirmation{}, fmt.Errorf("workercapture: %w", err)
	}
	return d.Records.Deliver(ctx, workerrelease.Operation{
		ID: d.ID, Epoch: d.Epoch, Wake: snapshot.Inventory.Wake, InventoryDigest: bound, Request: request,
	}, snapshot.Inventory, d.Send)
}
