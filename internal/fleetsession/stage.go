package fleetsession

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
)

// The steps of a stage: disks are staged for a create, a checkout is made
// anew for it, or what was staged for it is discarded.
const (
	StageStep   = "stage"
	FreshStep   = "fresh"
	DiscardStep = "discard"
)

var (
	// ErrStageRefused is every refusal of a step that names no create the
	// link's controller may stage disks for here.
	ErrStageRefused = errors.New("fleet sessions: stage refused")
	// ErrStageHeld is a discard for a session this machine has, had or
	// may have made a VM for. Nothing staged is removed for it: a VM's
	// disks leave with the VM, by a release.
	ErrStageHeld = errors.New("fleet sessions: the session's disks are held")
)

// Staged runs keep, which carries out one step of a stage for the create b
// names, for the controller of l, and returns keep's error. It is not a
// Host call, and nothing carries one to it yet.
//
// The team is l's, and b must name it. Staged waits the turn the session's
// creates, exports and releases take and keeps it until keep has returned,
// so no VM of the session is made or removed meanwhile. The session must
// have nothing on this machine: no record of the checks, no VM of the
// machine, and no record of b's generation having ended here. A discard
// that finds any of them, or cannot read one, is answered ErrStageHeld
// before keep runs: it removes only what was staged for a create that
// made nothing. Any other step is then refused.
//
// A stage and a fresh checkout also need the machine to take a new VM for
// the team, as a create does: its limits are in force, the operator's
// documents refuse the team no new create, and its order at l's epoch is
// an assignment. A discard does not: a team that is withdrawn here still
// discards what it staged.
func (r *Residents) Staged(ctx context.Context, l *workercheck.Link, b hostvm.Binding, step string, keep func() error) error {
	ctx = WithLink(ctx, l)
	team, err := r.sessions.Team(ctx)
	switch {
	case err != nil:
		return refused(err)
	case b.Team != team:
		return fmt.Errorf("%w: the create is not of this link's team", ErrStageRefused)
	case b.Run == "" || b.Generation < 1 || b.Create == "":
		return fmt.Errorf("%w: the request names no session, generation or create", ErrStageRefused)
	case step != StageStep && step != FreshStep && step != DiscardStep:
		return fmt.Errorf("%w: no such step", ErrStageRefused)
	}
	leave, err := r.turn(ctx, team.String()+"/"+b.Run)
	if err != nil {
		return err
	}
	defer leave()
	if err = r.unmade(ctx, l, b); err != nil {
		if step == DiscardStep {
			return fmt.Errorf("%w: %w", ErrStageHeld, err)
		}
		return fmt.Errorf("%w: %w", ErrStageRefused, err)
	}
	if step != DiscardStep {
		if err = r.sessions.MayStart(l.Team); err == nil {
			err = r.sessions.worker.Standing(l)
		}
		if err == nil && !slices.ContainsFunc(r.sessions.worker.DialTargets(), func(t workercheck.DialTarget) bool {
			return t.Team == l.Team && !t.Withdrawn && t.Epoch == l.Epoch
		}) {
			err = errors.New("the team's serve order assigns it nothing new here")
		}
		if err != nil {
			return fmt.Errorf("%w: %w", ErrStageRefused, err)
		}
	}
	return keep()
}

// unmade is nil while this machine has made nothing for the session of b:
// the checks record no create of it for l's controller, none of b's
// generation ended here, and the machine holds no VM of the session,
// whoever made it. What cannot be read counts as made. The session's turn
// is held, and ctx carries l.
func (r *Residents) unmade(ctx context.Context, l *workercheck.Link, b hostvm.Binding) error {
	switch _, err := r.sessions.worker.VM(l, b.Run); {
	case err == nil:
		return errors.New("the session has a create on this machine")
	case !errors.Is(err, workercheck.ErrNoSuchSession):
		return errors.New("the session's record on this machine cannot be read")
	}
	switch _, err := r.sessions.worker.Admitted(l, b.Run, b.Generation); {
	case err == nil:
		return errors.New("the generation was made on this machine before")
	case !errors.Is(err, workercheck.ErrNoSuchSession):
		return errors.New("what the generation was admitted under here cannot be read")
	}
	switch made, err := r.teams.Made(ctx, b.Run); {
	case err != nil:
		return errors.New("this machine cannot read the session's VM")
	case made != 0:
		return errors.New("the session has a VM on this machine")
	}
	return nil
}
