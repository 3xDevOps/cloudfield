package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/harness/native"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
)

// FrozenReplay comes from independent confirmation of the original cut
// and of one later reservation. Neither is a grant to create a VM.
type FrozenReplay struct {
	Sidecar, Selection, PriorDigest artifact.Digest
	Result                          workerrelease.Confirmation
	Prior, Next                     workerplacement.Reservation
	Edit                            string
	Pin                             draft.Request
	Publication                     draft.Result
	Program                         vmimage.ProgramVersion
}

// FrozenPlacement supplies the restored controller's current scope and
// reservation. The caller holds the writer and the session during staging.
type FrozenPlacement func(context.Context, string, int64) (workerplacement.Scope, workerplacement.Reservation, error)

func (r FrozenReplay) destination(ctx context.Context, live FrozenPlacement) (workerplacement.Scope, error) {
	d, old := r.Next, r.Prior
	q := d.Request
	var none workerplacement.Scope
	if live == nil || q.Session != r.Pin.Session || q.Session != old.Request.Session || q.Generation <= old.Request.Generation ||
		q.Kind != string(vmkind.Session) || q.Version != placementv1.Version ||
		d.Worker == old.Worker || d.Worker == store.WorkersNone || q.CreateID == old.Request.CreateID ||
		d.ImageDigest != r.Publication.Digest || d.ImageDigest != old.ImageDigest {
		return none, store.ErrConflict
	}
	scope, got, err := live(ctx, q.Session, q.Generation)
	if err != nil {
		return none, err
	}
	if got != d || !d.Unopened(time.Now()) || d.Operator != scope.Operator || q.Cell != scope.Cell ||
		q.Controller != scope.Controller || q.Team != scope.Team || q.Epoch != scope.Epoch {
		return none, store.ErrConflict
	}
	return scope, ctx.Err()
}

// FrozenCut contains only trusted resources of one restored controller.
// The caller keeps this view immutable for the duration of recovery.
type FrozenCut struct {
	Root    *os.File
	DB      *store.DB
	Objects *artifact.Folder
	Git     *gitengine.Engine
	Scratch string
}

func (r FrozenReplay) inspect(ctx context.Context, cut FrozenCut) (store.FrozenWorker, workerrelease.Operation, error) {
	root, db := cut.Root, cut.DB
	var none store.FrozenWorker
	var empty workerrelease.Operation
	run := r.Pin.Session
	s := RecoverySession{Edit: r.Edit, Pin: r.Pin, Publication: r.Publication, Program: r.Program}
	if root == nil || db == nil || cut.Git == nil || !guest.ValidCheckoutKey(run) || !s.validPublication(run, r.Prior.Request.Team) {
		return none, empty, store.ErrConflict
	}
	read := cutReader(func(rel string) (*os.File, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return OpenCutFile(root, rel)
	})
	op, err := workerrelease.Pending(r.Result.ID, func(name string) ([]byte, error) {
		return read("workers/releases/" + name)
	})
	if err != nil {
		return none, empty, err
	}
	key := workerplacement.Key{Operator: r.Prior.Operator, Cell: r.Prior.Request.Cell, Team: op.Request.Team,
		Session: run, Generation: op.Request.Generation}
	name := key.RecordName()
	data, err := read("workers/reservations/" + name)
	if err != nil {
		return none, empty, err
	}
	prior, err := workerplacement.InspectReservation(name, data)
	if err != nil {
		return none, empty, err
	}
	if sha256.Sum256(data) != r.PriorDigest || prior != r.Prior {
		return none, empty, store.ErrConflict
	}
	raw, err := read("scheduler/" + run + ".json")
	if err != nil {
		return none, empty, err
	}
	if sha256.Sum256(raw) != r.Sidecar {
		return none, empty, store.ErrConflict
	}
	row, err := db.GetRun(ctx, domain.RunID(run))
	if err != nil {
		return none, empty, err
	}
	if string(row.HomeMember()) != r.Publication.Member || string(row.MemberID) != r.Publication.Member {
		return none, empty, store.ErrConflict
	}
	if err = s.checkPublication(ctx, db, &prior); err != nil {
		return none, empty, err
	}
	proof, selection, err := scheduler.InspectFrozenWorker(ctx, db, raw, row.ID)
	if err != nil {
		return none, empty, err
	}
	if selection != r.Selection {
		return none, empty, store.ErrConflict
	}
	if err = cut.Git.VerifyCaptured(ctx, row, []artifact.Receipt{proof.Tree, proof.Carry}); err != nil {
		return none, empty, err
	}
	if err = checkFrozenProfile(ctx, root, db, proof); err != nil {
		return none, empty, err
	}
	return proof, op, nil
}

func checkFrozenProfile(ctx context.Context, root *os.File, db *store.DB, p store.FrozenWorker) error {
	ref, previous, err := db.WorkerNativePair(ctx, p.Intent, artifact.Digest{})
	if err != nil {
		return err
	}
	if ref != p.Native {
		return store.ErrConflict
	}
	run := string(p.Intent.Run)
	open := func(rel string) (*os.File, error) { return OpenCutFile(root, filepath.Join("native", run, rel)) }
	if previous != nil {
		if err = native.VerifyCopy(ctx, *previous, open); err != nil {
			return err
		}
	}
	if err = native.VerifyCopy(ctx, ref, open); err != nil {
		return err
	}
	if ref.Scope.ACPHistory != (artifact.Digest{}) {
		history, err := OpenCutFile(root, "transcripts/"+run+".items.jsonl")
		if err != nil {
			return err
		}
		digest, err := acphost.SealedHistoryDigest(history)
		if err = errors.Join(err, history.Close()); err != nil {
			return err
		}
		if digest != ref.Scope.ACPHistory {
			return store.ErrConflict
		}
	}
	return ctx.Err()
}

// StageState fills only the held destination's private state. The returned
// recovery is bound to that target for checkout and profile restoration.
// Only the caller can authorize creation or handover, after separate checks.
func (r FrozenReplay) StageState(ctx context.Context, cut FrozenCut, live FrozenPlacement, link FrozenLookup, install workerrecovery.Install) (*workerrecovery.FrozenRecovery, error) {
	if install == nil {
		return nil, store.ErrConflict
	}
	proof, op, err := r.inspect(ctx, cut)
	if err != nil {
		return nil, err
	}
	scope, err := r.destination(ctx, live)
	if err != nil {
		return nil, err
	}
	if err = LookupFrozenResult(ctx, scope, r.Prior, proof, op, r.Result, link); err != nil {
		return nil, err
	}
	c, err := workerrecovery.New(scope.Team, cut.DB, cut.Objects, cut.Scratch)
	if err != nil {
		return nil, err
	}
	i := proof.Intent
	dst := workerrecovery.Target{Source: workerrecovery.Session{Team: i.Team, Worker: i.Worker, Run: i.Run, Generation: i.Generation},
		Worker: r.Next.Worker, Generation: r.Next.Request.Generation}
	frozen, err := c.Frozen(ctx, dst, proof)
	if err != nil {
		return nil, err
	}
	if _, err = frozen.Restore(ctx, dst, nil, func(ctx context.Context, to workerrecovery.Target, disks workerrecovery.Restore) error {
		if _, err := r.destination(ctx, live); err != nil {
			return err
		}
		return install(ctx, to, disks)
	}); err != nil {
		return nil, err
	}
	if _, err = r.destination(ctx, live); err != nil {
		return nil, err
	}
	return frozen, nil
}
