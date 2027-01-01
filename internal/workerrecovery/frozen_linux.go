package workerrecovery

import (
	"context"
	"errors"
	"io"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/harness/native"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// FrozenRecovery stages one verified capture on a fresh worker. The caller
// holds the session and binds the installer and held guest to the target.
type FrozenRecovery struct {
	controller *Controller
	target     Target
	proof      store.FrozenWorker
}

// ResumeNative fills a private staging home, never the source profile.
// The caller supplies the restored controller history separately and, for
// a VM-backed profile, the read-only view of the selected state disk.
func (f *FrozenRecovery) ResumeNative(ctx context.Context, dst Target, profiles native.Profiles, target native.Profile, history io.ReadSeeker, uid, gid int) error {
	if _, err := f.check(ctx, dst); err != nil {
		return err
	}
	ref := f.proof.Native
	if target.Home == nil || (target.VM != nil) != ref.Scope.CodexVM || (history != nil) != (ref.Scope.ACPHistory != (artifact.Digest{})) {
		return store.ErrConflict
	}
	if history != nil {
		if _, err := history.Seek(0, io.SeekStart); err != nil {
			return err
		}
		digest, err := acphost.SealedHistoryDigest(history)
		if err != nil || digest != ref.Scope.ACPHistory {
			return errors.Join(store.ErrConflict, err)
		}
	}
	if err := profiles.Resume(ctx, target, ref, history, uid, gid); err != nil {
		return err
	}
	_, err := f.check(ctx, dst)
	return err
}

// Frozen binds the caller's verified selection without deciding a release
// or changing the placement of the original sandbox.
func (c *Controller) Frozen(ctx context.Context, dst Target, proof store.FrozenWorker) (*FrozenRecovery, error) {
	i := proof.Intent
	if dst.Source != (Session{Team: i.Team, Worker: i.Worker, Run: i.Run, Generation: i.Generation}) ||
		dst.Worker == store.WorkersNone || proof.Point.Manifest == (artifact.Digest{}) {
		return nil, store.ErrConflict
	}
	proof.Point.At = proof.Point.At.UTC()
	proof.Tree.At = proof.Tree.At.UTC()
	proof.Carry.At = proof.Carry.At.UTC()
	f := &FrozenRecovery{controller: c, target: dst, proof: proof}
	if _, err := f.check(ctx, dst); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *FrozenRecovery) check(ctx context.Context, dst Target) (*domain.Run, error) {
	if f == nil || f.controller == nil || dst != f.target {
		return nil, store.ErrConflict
	}
	run, err := f.controller.target(ctx, dst)
	if err != nil {
		return nil, err
	}
	p := &f.proof
	again, err := f.controller.db.FrozenWorker(ctx, p.Intent, p.Tree.At, p.Point.Manifest)
	if err != nil {
		return nil, err
	}
	if again != *p {
		return nil, store.ErrConflict
	}
	return run, nil
}

type frozenPoint artifact.Digest

func (p frozenPoint) SavedState(*domain.Run) (artifact.Digest, error) {
	return artifact.Digest(p), nil
}

// Restore takes only the selected state disk, even when a running save
// names another point. A park selected during recovery cannot replace it.
func (f *FrozenRecovery) Restore(ctx context.Context, dst Target, _ Saves, install Install) (artifact.Point, error) {
	if install == nil {
		return artifact.Point{}, errors.New("workerrecovery: missing installer")
	}
	if _, err := f.check(ctx, dst); err != nil {
		return artifact.Point{}, err
	}
	point, err := f.controller.Restore(ctx, dst, frozenPoint(f.proof.Point.Manifest), func(ctx context.Context, to Target, disks Restore) error {
		if disks.Park != nil || disks.Point != f.proof.Point {
			return store.ErrConflict
		}
		if _, err := f.check(ctx, to); err != nil {
			return err
		}
		return install(ctx, to, disks)
	})
	if err != nil {
		return artifact.Point{}, err
	}
	if _, err = f.check(ctx, dst); err != nil {
		return artifact.Point{}, err
	}
	return point, nil
}

func (f *FrozenRecovery) PrepareGit(ctx context.Context, dst Target, engine *gitengine.Engine, g *guest.Git) (string, error) {
	if engine == nil || g == nil {
		return "", errors.New("workerrecovery: missing checkout recovery binding")
	}
	run, err := f.check(ctx, dst)
	if err != nil {
		return "", err
	}
	head, err := engine.PrepareFrozenGit(ctx, run, []artifact.Receipt{f.proof.Tree, f.proof.Carry}, g)
	if err != nil {
		return "", err
	}
	if _, err = f.check(ctx, dst); err != nil {
		return "", err
	}
	return head, nil
}

func (f *FrozenRecovery) RestoreGit(ctx context.Context, dst Target, engine *gitengine.Engine, g *guest.Git, apply ApplyFiles) error {
	if engine == nil || g == nil || apply == nil {
		return errors.New("workerrecovery: incomplete checkout recovery binding")
	}
	run, err := f.check(ctx, dst)
	if err != nil {
		return err
	}
	if err = engine.RestoreFrozenGit(ctx, run, []artifact.Receipt{f.proof.Tree, f.proof.Carry}, g, apply); err != nil {
		return err
	}
	_, err = f.check(ctx, dst)
	return err
}
