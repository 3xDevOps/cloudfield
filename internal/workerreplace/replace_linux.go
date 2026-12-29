package workerreplace

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// ErrUnknown is a replacement whose handover may or may not have been
// kept: nothing was discarded, and the session's row says which it is.
var ErrUnknown = errors.New("workerreplace: the handover's outcome is unknown")

// Recovery is the part of *workerrecovery.Controller a replacement uses.
type Recovery interface {
	Restore(ctx context.Context, dst workerrecovery.Target, saves workerrecovery.Saves, install workerrecovery.Install) (artifact.Point, error)
	PrepareGit(ctx context.Context, dst workerrecovery.Target, engine *gitengine.Engine, g *guest.Git) (string, error)
	RestoreGit(ctx context.Context, dst workerrecovery.Target, engine *gitengine.Engine, g *guest.Git, apply workerrecovery.ApplyFiles) error
}

var _ Recovery = (*workerrecovery.Controller)(nil)

// Worker is the replacement machine as the caller reaches it on its own
// authenticated link, which the caller has bound to dst's team, session,
// create and generation. No controller path, key or secret crosses it.
type Worker interface {
	// Stage takes the disks of dst, reading each stream to its end and
	// checking it against the point's and the park's digest and size, and
	// keeps them where only a create of exactly dst finds them. It boots
	// nothing.
	Stage(ctx context.Context, dst workerrecovery.Target, disks workerrecovery.Restore) error
	// Fresh makes dst's checkout anew from the session's recorded base,
	// where Stage was given none.
	Fresh(ctx context.Context, dst workerrecovery.Target) error
	// Make makes dst's VM from what was staged and does not start it:
	// where a parked checkout was staged, which is whole as it is.
	Make(ctx context.Context, dst workerrecovery.Target) error
	// Guest makes dst's VM from what was staged and starts it with its
	// agent held.
	Guest(ctx context.Context, dst workerrecovery.Target) (Guest, error)
	// Discard removes all it staged, made or started for dst.
	Discard(ctx context.Context, dst workerrecovery.Target) error
}

// Guest is the held VM of one replacement, of its generation alone.
type Guest interface {
	// Git is the VM's git service.
	Git() *guest.Git
	// Setup sets up the session's checkout at head, for the first time.
	Setup(ctx context.Context, head string) error
	// Apply is workerrecovery.ApplyFiles on that checkout.
	Apply(ctx context.Context, key domain.RunID, head, tree string) error
	Close() error
}

// Records is the part of *store.DB that hands a session over.
type Records interface {
	HandOverRun(ctx context.Context, h store.Handover) error
	RunHandover(ctx context.Context, run domain.RunID, generation int64) (store.Handover, error)
}

var _ Records = (*store.DB)(nil)

// Replacement restores a session whose machine is lost on another one.
// Every field is set.
type Replacement struct {
	Recovery Recovery
	Engine   *gitengine.Engine
	Worker   Worker
	Records  Records
	// Fenced answers when src's machine was found lost, and an error
	// unless that machine is fenced from src's team now. Silence from a
	// machine is not its loss.
	Fenced func(ctx context.Context, src workerrecovery.Session) (lostAt time.Time, err error)
	// Reserved answers an error unless dst is the placement held for the
	// session now, at the generation its machines' records were
	// reconciled to.
	Reserved func(ctx context.Context, dst workerrecovery.Target) error
	Now      func() time.Time
}

// Replace restores dst.Source on dst and hands the session over to it. Its
// caller holds whatever excludes every other start, move and removal of
// the session until Replace has returned.
//
// The session's row names the machine it left until the handover: the
// disks are staged, and where no checkout was parked the git work is
// restored into the held VM, before anything is recorded. Fenced and
// Reserved are asked before anything is staged and again before the
// handover, and must answer the same.
//
// After any error but ErrUnknown the session is where it was and what was
// staged for dst is discarded. A handover whose answer was lost is read
// back: kept, it is the replacement's success; not kept, the replacement
// is discarded; unreadable, the error wraps ErrUnknown and nothing is
// discarded.
//
// The handover an earlier Replace kept is read first, and nothing is
// staged or discarded once the session has left dst.Source: kept for dst,
// with Fenced and Reserved answering as recorded, it is this one's success
// with the point as RunHandover gives it; unreadable, the error wraps
// ErrUnknown.
func (r Replacement) Replace(ctx context.Context, dst workerrecovery.Target) (artifact.Point, error) {
	prior, err := r.Records.RunHandover(ctx, dst.Source.Run, dst.Source.Generation)
	if err == nil {
		return r.kept(ctx, dst, prior)
	}
	if !errors.Is(err, store.ErrNotFound) {
		return artifact.Point{}, fmt.Errorf("%w: %w", ErrUnknown, err)
	}
	lostAt, err := r.evidence(ctx, dst)
	if err != nil {
		return artifact.Point{}, err
	}
	point, err := r.restore(ctx, dst)
	if err == nil {
		var again time.Time
		if again, err = r.evidence(ctx, dst); err == nil && !again.Equal(lostAt) {
			err = errors.New("workerreplace: the loss is not the one the replacement began on")
		}
	}
	if err != nil {
		return artifact.Point{}, r.discard(ctx, dst, err)
	}
	h := store.Handover{
		Run: dst.Source.Run, FromMachine: dst.Source.Worker, FromGeneration: dst.Source.Generation,
		ToMachine: dst.Worker, ToGeneration: dst.Generation, Point: point, LostAt: lostAt, At: r.Now(),
	}
	if err = r.Records.HandOverRun(ctx, h); err == nil {
		return point, nil
	}
	// The read outlives a caller that gave up during the commit.
	kept, readErr := r.Records.RunHandover(context.WithoutCancel(ctx), h.Run, h.FromGeneration)
	switch {
	case readErr == nil && kept.ToMachine == h.ToMachine && kept.ToGeneration == h.ToGeneration:
		return point, nil
	case readErr == nil || errors.Is(readErr, store.ErrNotFound):
		return artifact.Point{}, r.discard(ctx, dst, err)
	}
	return artifact.Point{}, fmt.Errorf("%w: %w", ErrUnknown, errors.Join(err, readErr))
}

// kept answers for prior, the handover already recorded of dst.Source.
func (r Replacement) kept(ctx context.Context, dst workerrecovery.Target, prior store.Handover) (artifact.Point, error) {
	if prior.FromMachine != dst.Source.Worker || prior.ToMachine != dst.Worker || prior.ToGeneration != dst.Generation {
		return artifact.Point{}, fmt.Errorf("workerreplace: the session was handed over from %s to %s generation %d: %w",
			prior.FromMachine, prior.ToMachine, prior.ToGeneration, store.ErrConflict)
	}
	lostAt, err := r.evidence(ctx, dst)
	if err == nil && !lostAt.Equal(prior.LostAt) {
		err = errors.New("workerreplace: the loss is not the one the handover recorded")
	}
	if err != nil {
		return artifact.Point{}, err
	}
	return prior.Point, nil
}

// evidence is when the source was found lost, while it is fenced and dst
// is still reserved.
func (r Replacement) evidence(ctx context.Context, dst workerrecovery.Target) (time.Time, error) {
	lostAt, err := r.Fenced(ctx, dst.Source)
	if err == nil && lostAt.IsZero() {
		err = errors.New("workerreplace: the loss has no time")
	}
	if err == nil {
		err = r.Reserved(ctx, dst)
	}
	return lostAt, err
}

func (r Replacement) restore(ctx context.Context, dst workerrecovery.Target) (point artifact.Point, err error) {
	parked := false
	point, err = r.Recovery.Restore(ctx, dst, r.Engine, func(ctx context.Context, to workerrecovery.Target, disks workerrecovery.Restore) error {
		parked = disks.Park != nil
		return r.Worker.Stage(ctx, to, disks)
	})
	// A parked checkout is whole, its index too: no git work is replayed
	// over it. Its VM is made and left as the session's was, not started,
	// so the session is handed over only to a VM that exists.
	if err != nil {
		return point, err
	}
	if parked {
		return point, r.Worker.Make(ctx, dst)
	}
	if err = r.Worker.Fresh(ctx, dst); err != nil {
		return point, err
	}
	held, err := r.Worker.Guest(ctx, dst)
	if err != nil {
		return point, err
	}
	defer func() { err = errors.Join(err, held.Close()) }()
	head, err := r.Recovery.PrepareGit(ctx, dst, r.Engine, held.Git())
	if err == nil && head == "" {
		err = errors.New("workerreplace: the session has no staged commit")
	}
	if err == nil {
		err = held.Setup(ctx, head)
	}
	if err == nil {
		err = r.Recovery.RestoreGit(ctx, dst, r.Engine, held.Git(), held.Apply)
	}
	return point, err
}

// discard removes what was staged for dst after err, which it returns.
func (r Replacement) discard(ctx context.Context, dst workerrecovery.Target, err error) error {
	if left := r.Worker.Discard(context.WithoutCancel(ctx), dst); left != nil {
		return errors.Join(err, fmt.Errorf("workerreplace: discard the replacement: %w", left))
	}
	return err
}
