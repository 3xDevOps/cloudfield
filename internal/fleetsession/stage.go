package fleetsession

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
)

// ErrStageRefused is every refusal of a stage or a discard that names no
// create the link's controller may stage disks for here.
var ErrStageRefused = errors.New("fleet sessions: stage refused")

// errUnmade stands for the machine's own reason, which names its paths.
var errUnmade = errors.New("this machine did not remove the VM made for the create, which it still accounts for")

// Staging runs keep, which keeps the disks staged for the create b names,
// for the controller of l, and returns keep's error. It is not a Host
// call, and nothing carries one to it yet.
//
// The team is l's, and b must name it. Staging waits the turn the
// session's creates, exports and releases take and keeps it until keep
// has returned, so the session has no VM made or removed meanwhile. The
// session must have nothing here that b's create did not make: no record
// of the checks and no VM of the machine, or the record and the VM of
// exactly b's generation and create. A generation that ended here is not
// staged for again. The machine must take a new VM for the team, as a
// create asks: its limits are in force, the operator's documents refuse
// the team no new create, and its order at l's epoch is an assignment.
func (r *Residents) Staging(ctx context.Context, l *workercheck.Link, b hostvm.Binding, keep func() error) error {
	leave, err := r.staged(ctx, l, b, false)
	if err != nil {
		return err
	}
	defer leave()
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
	return keep()
}

// Discarding removes the VM this machine made under exactly the create b
// names, if it made one, then runs keep, which removes what was staged
// for that create, and returns keep's error. It is not a Host call, and
// nothing carries one to it yet.
//
// It waits and keeps the session's turn, and asks of the session what
// Staging asks, but not that the machine takes a new VM: a team that is
// withdrawn here still discards, though not while its VMs are held at the
// machine's fence. The VM is removed only while the machine
// reads it as never started: one that started holds what its session
// wrote, and leaves by a release. Once the machine holds no VM of the
// session, the checks retire the generation, which is not made again. A
// discard of a create whose generation the checks already retired removes
// no VM and runs keep.
func (r *Residents) Discarding(ctx context.Context, l *workercheck.Link, b hostvm.Binding, keep func() error) error {
	leave, err := r.staged(ctx, l, b, true)
	if err != nil {
		return err
	}
	defer leave()
	done, err := r.during(l.Team)
	if err != nil {
		return err
	}
	defer done()
	if err = r.unmake(WithLink(ctx, l), l, b); err != nil {
		return err
	}
	return keep()
}

// staged takes the turn of b's session for the controller of l, once what
// the session has here is nothing or of b's create alone, and returns
// what gives the turn up. ended lets b name a generation the checks
// retired under b's create.
func (r *Residents) staged(ctx context.Context, l *workercheck.Link, b hostvm.Binding, ended bool) (leave func(), err error) {
	ctx = WithLink(ctx, l)
	team, err := r.sessions.Team(ctx)
	switch {
	case err != nil:
		return nil, refused(err)
	case b.Team != team:
		return nil, fmt.Errorf("%w: the create is not of this link's team", ErrStageRefused)
	case b.Run == "" || b.Generation < 1 || b.Create == "":
		return nil, fmt.Errorf("%w: the request names no session, generation or create", ErrStageRefused)
	}
	if leave, err = r.turn(ctx, team.String()+"/"+b.Run); err != nil {
		return nil, err
	}
	if err = r.only(ctx, l, b, ended); err != nil {
		leave()
		return nil, err
	}
	return leave, nil
}

// only is nil while the session of b has nothing on this machine, or what
// the create b names made and nothing else. The session's turn is held.
func (r *Residents) only(ctx context.Context, l *workercheck.Link, b hostvm.Binding, ended bool) error {
	record, err := r.sessions.worker.VM(l, b.Run)
	held := err == nil
	switch {
	case err != nil && !errors.Is(err, workercheck.ErrNoSuchSession):
		return refused(err)
	case held && (record.Generation != b.Generation || record.Grant != b.Create || record.Admission.CreateID != b.Create):
		return fmt.Errorf("%w: the session's record on this machine is of another generation or create", ErrStageRefused)
	}
	if !held {
		switch was, admitErr := r.sessions.worker.Admitted(l, b.Run, b.Generation); {
		case errors.Is(admitErr, workercheck.ErrNoSuchSession):
		case admitErr != nil:
			return fmt.Errorf("%w: what the generation was admitted under here cannot be read", ErrStageRefused)
		case !ended || was.CreateID != b.Create:
			return fmt.Errorf("%w: the generation ended on this machine", ErrStageRefused)
		}
	}
	made, err := r.teams.Made(ctx, b.Run)
	if err != nil {
		return errUnread
	}
	if made != 0 && (!held || made != b.Generation) {
		return fmt.Errorf("%w: the session has a VM on this machine that the create did not make", ErrStageRefused)
	}
	return nil
}

// unmake removes the VM of the create b names, which only has let
// through, and has the checks retire its generation. ctx carries l.
func (r *Residents) unmake(ctx context.Context, l *workercheck.Link, b hostvm.Binding) error {
	record, err := r.sessions.worker.VM(l, b.Run)
	if errors.Is(err, workercheck.ErrNoSuchSession) {
		return nil
	}
	if err != nil {
		return refused(err)
	}
	made, err := r.teams.Made(ctx, b.Run)
	if err != nil {
		return errUnread
	}
	if made != 0 {
		vms, listErr := r.teams.Sessions(ctx, map[string]int64{b.Run: b.Generation})
		if listErr != nil || len(vms) != 1 {
			slog.Warn("fleet sessions: a VM to discard cannot be read", "team", l.Team, "session", b.Run, "generation", b.Generation, "error", listErr)
			return errUnmade
		}
		if vms[0].GetBooted() || vms[0].GetBoots() != 0 {
			return fmt.Errorf("%w: the VM has started, and leaves by a release", ErrStageRefused)
		}
		answer, callErr := r.teams.Call(ctx, &hostpb.CallRequest{
			OpId: orderCallID(record, "unmake"), RunId: b.Run, Generation: b.Generation, Seq: vms[0].GetSeq() + 1, Op: "destroy",
		})
		if callErr == nil && answer.GetStatus() != hostcall.StatusDone {
			callErr = fmt.Errorf("the removal was answered %s", answer.GetStatus())
		}
		if callErr == nil {
			if made, callErr = r.teams.Made(ctx, b.Run); callErr == nil && made != 0 {
				callErr = fmt.Errorf("the machine holds a VM of generation %d", made)
			}
		}
		if callErr != nil {
			slog.Warn("fleet sessions: a VM is not discarded", "team", l.Team, "session", b.Run, "generation", b.Generation, "error", callErr)
			return errUnmade
		}
	}
	if err = r.sessions.worker.Destroy(l, b.Run, b.Generation); err != nil {
		slog.Warn("fleet sessions: the checks did not retire a discarded generation", "team", l.Team, "session", b.Run, "generation", b.Generation, "error", err)
		return errUnmade
	}
	return nil
}
