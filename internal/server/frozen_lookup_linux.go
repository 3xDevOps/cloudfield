package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// FrozenLookup reads a completed operation on the authenticated current link.
type FrozenLookup interface {
	LookupRelease(context.Context, workerrelease.Operation) (workerrelease.Confirmation, error)
}

// FrozenOperation builds the pending record for an offline cut. The
// original admission and stopped inventory must come from the worker.
// A completed pause alone cannot establish a stopped inventory.
func FrozenOperation(scope workerplacement.Scope, prior workerplacement.Reservation, proof store.FrozenWorker, a workercheck.Admission, inv workerrelease.Inventory) (workerrelease.Operation, error) {
	var none workerrelease.Operation
	i, n := proof.Intent, proof.Native.Scope
	var zero artifact.Digest
	if scope.Operator == "" || scope.Cell == "" || scope.Team == "" || scope.Controller == "" ||
		scope.Team != i.Team || scope.Controller != i.Controller || scope.Epoch != i.Epoch ||
		i.Worker == "" || i.Worker == store.WorkersNone ||
		!guest.ValidCheckoutKey(string(i.Run)) || i.Generation < 1 || i.ID != timedReleaseID(i.Run, i.Generation, i.Wake) {
		return none, store.ErrConflict
	}
	create, err := madeCreate(prior, prior.Revision > 0, scope, i.Run, i.Generation, i.Worker)
	if err != nil {
		return none, err
	}

	if prior.Boot.State != hostcall.StatusDone || prior.Request.Kind != string(vmkind.Session) || create != i.CreateID ||
		a.Under != workercheck.UnderOrder || a.GrantID == "" || a.GrantID != prior.OrderRef || a.LeaseID != "" ||
		a.CreateID != create || a.Epoch < 1 || a.Epoch != prior.Request.Epoch || a.Epoch > i.Epoch ||
		a.Seq < 1 || a.Seq != prior.Seq || a.CreatedAt.IsZero() {
		return none, store.ErrConflict
	}
	mode := domain.LaunchMode(n.Mode)
	if proof.PauseID == "" || n.Attempt < 1 || proof.Native.Pin == zero || n.Profile == zero || n.Image == zero ||
		hex.EncodeToString(n.Image[:]) != prior.ImageDigest || n.Team != i.Team || n.Run != i.Run || n.Worker != i.Worker ||
		n.Generation != i.Generation || n.Wake != i.Wake || n.ControllerRevision != i.Epoch ||
		!mode.Interactive() || mode == domain.LaunchACP && n.ACPHistory == zero || !domain.ValidAgentSessionID(n.NativeID) {
		return none, store.ErrConflict
	}
	p := proof.Point
	if p.Live || (n.CodexVM || n.Adapter == "codex") && !p.Clean || proof.Tree.Kind != "tree" || proof.Carry.Kind != "carry" ||
		!proof.Tree.At.Equal(proof.Carry.At) || proof.Tree.Clean != proof.Carry.Clean {
		return none, store.ErrConflict
	}
	if inv.Worker != i.Worker || !inv.Booted || !inv.Stopped || inv.Wake != i.Wake || inv.Disk != p.Disk ||
		len(inv.Checkouts) != 1 || inv.Checkouts[0] != i.Run {
		return none, store.ErrConflict
	}
	state := artifact.Receipt{Kind: "state", Run: p.Run, Generation: p.Generation, Wake: p.Wake,
		At: p.At, Clean: p.Clean, Manifest: p.Manifest, Disk: p.Disk, Size: p.Size}
	op := workerrelease.Operation{ID: i.ID, Epoch: i.Epoch, Wake: i.Wake, Request: workerrelease.Request{
		Worker: i.Worker, Team: i.Team, Controller: i.Controller, CreateID: i.CreateID, Run: i.Run, Generation: i.Generation,
		Admission: a, Receipts: []artifact.Receipt{state, proof.Tree, proof.Carry}}}
	if err = artifact.VerifyDelete(i.Run, i.Generation, i.Wake, p.Disk, inv.Checkouts, op.Request.Receipts); err != nil {
		return none, err
	}
	op.InventoryDigest, err = op.BindInventory(inv)
	if err != nil {
		return none, err
	}
	return op, nil
}

// LookupFrozenResult compares a pending operation from a restored controller
// with the result kept independently for the verified selection. The caller
// verifies the selection, including the pause and native profile, separately:
// the worker's operation digest covers the receipts, not the profile.
func LookupFrozenResult(ctx context.Context, current workerplacement.Scope, prior workerplacement.Reservation, proof store.FrozenWorker,
	op workerrelease.Operation, expected workerrelease.Confirmation, link FrozenLookup) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	i := proof.Intent
	if link == nil || current.Epoch <= i.Epoch || op.Frozen != nil || releaseIntent(op) != i || expected.ID != i.ID {
		return store.ErrConflict
	}
	// Reconstruct what the independent record and the earlier result
	// must both cover. Only the authenticated lookup can confirm it.
	current.Epoch = i.Epoch
	want, err := FrozenOperation(current, prior, proof, op.Request.Admission, workerrelease.Inventory{
		Worker: i.Worker, Booted: true, Stopped: true, Wake: i.Wake, Disk: proof.Point.Disk, Checkouts: []domain.RunID{i.Run}})
	if err != nil {
		return err
	}
	_, canonical, err := workerrelease.OperationRecord(want)
	if err != nil || sha256.Sum256(canonical) != expected.OperationDigest {
		return store.ErrConflict
	}
	digest, err := workerrelease.OperationDigest(op)
	if err != nil || digest != expected.OperationDigest {
		return store.ErrConflict
	}
	got, err := link.LookupRelease(ctx, op)
	if err != nil {
		return err
	}
	if got != expected {
		return store.ErrConflict
	}
	return ctx.Err()
}
