package server

import (
	"context"
	"encoding/hex"
	"slices"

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

// LookupFrozenResult compares a pending operation from a restored controller
// with the result kept independently for the verified selection. The caller
// verifies the selection, including the pause and native profile, separately:
// the worker's operation digest covers the receipts, not the profile.
func LookupFrozenResult(ctx context.Context, current workerplacement.Scope, prior workerplacement.Reservation, proof store.FrozenWorker,
	op workerrelease.Operation, expected workerrelease.Confirmation, link FrozenLookup) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	i, n := proof.Intent, proof.Native.Scope
	var zero artifact.Digest
	if link == nil || current.Operator == "" || current.Cell == "" || current.Team == "" || current.Controller == "" ||
		current.Team != i.Team || current.Controller != i.Controller || current.Epoch <= i.Epoch ||
		op.Frozen != nil || releaseIntent(op) != i || i.Worker == store.WorkersNone ||
		!guest.ValidCheckoutKey(string(i.Run)) || i.Generation < 1 || i.ID != timedReleaseID(i.Run, i.Generation, i.Wake) {
		return store.ErrConflict
	}
	create, err := madeCreate(prior, prior.Revision > 0, current, i.Run, i.Generation, i.Worker)
	if err != nil {
		return err
	}
	a := op.Request.Admission
	if prior.Boot.State != hostcall.StatusDone || prior.Request.Kind != string(vmkind.Session) || create != i.CreateID ||
		a.Under != workercheck.UnderOrder || a.GrantID == "" || a.GrantID != prior.OrderRef || a.LeaseID != "" ||
		a.CreateID != create || a.Epoch < 1 || a.Epoch != prior.Request.Epoch || a.Epoch > i.Epoch ||
		a.Seq < 1 || a.Seq != prior.Seq || a.CreatedAt.IsZero() {
		return store.ErrConflict
	}
	mode := domain.LaunchMode(n.Mode)
	if proof.PauseID == "" || n.Attempt < 1 || proof.Native.Pin == zero || n.Profile == zero || n.Image == zero ||
		hex.EncodeToString(n.Image[:]) != prior.ImageDigest || n.Team != i.Team || n.Run != i.Run || n.Worker != i.Worker ||
		n.Generation != i.Generation || n.Wake != i.Wake || n.ControllerRevision != i.Epoch ||
		!mode.Interactive() || mode == domain.LaunchACP && n.ACPHistory == zero || !domain.ValidAgentSessionID(n.NativeID) {
		return store.ErrConflict
	}
	p := proof.Point
	if p.Live || (n.CodexVM || n.Adapter == "codex") && !p.Clean || proof.Tree.Kind != "tree" || proof.Carry.Kind != "carry" ||
		!proof.Tree.At.Equal(proof.Carry.At) || proof.Tree.Clean != proof.Carry.Clean || len(op.Request.Receipts) != 3 {
		return store.ErrConflict
	}
	checkouts := []domain.RunID{i.Run}
	op.Request.Receipts = slices.Clone(op.Request.Receipts)
	if err = artifact.VerifyDelete(i.Run, i.Generation, i.Wake, p.Disk, checkouts, op.Request.Receipts); err != nil {
		return err
	}
	state := artifact.Receipt{Kind: "state", Run: p.Run, Generation: p.Generation, Wake: p.Wake,
		At: p.At, Clean: p.Clean, Manifest: p.Manifest, Disk: p.Disk, Size: p.Size}
	for _, got := range op.Request.Receipts {
		var want artifact.Receipt
		switch got.Kind {
		case "tree":
			want = proof.Tree
		case "carry":
			want = proof.Carry
		case "state":
			want = state
		default:
			return store.ErrConflict
		}
		got.At, want.At = got.At.UTC(), want.At.UTC()
		if got != want {
			return store.ErrConflict
		}
	}
	inventory, err := op.BindInventory(workerrelease.Inventory{Worker: i.Worker, Booted: true, Stopped: true,
		Wake: i.Wake, Disk: p.Disk, Checkouts: checkouts})
	if err != nil || inventory != op.InventoryDigest {
		return store.ErrConflict
	}
	digest, err := workerrelease.OperationDigest(op)
	if err != nil || expected.ID != i.ID || expected.OperationDigest == zero || expected.OperationDigest != digest {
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
