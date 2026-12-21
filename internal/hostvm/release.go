package hostvm

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// ErrBegun is every failure of a removal that Release or Finish has
// begun: part of the VM may be gone, and only Finish with the same mark
// goes on with it.
var ErrBegun = errors.New("hostvm: a removal has begun")

// Releaser is the part of *vm.Host that removes a stopped VM whole. An
// engine without it releases no VM.
type Releaser interface {
	Release(ctx context.Context, key string, decide func(vm.Held) (mark string, err error), gone func() error) error
	FinishRelease(ctx context.Context, key, mark string, gone func() error) error
}

var _ Releaser = (*vm.Host)(nil)

// Dropper is a Disks that also removes the disks it holds for one
// generation of a team's session. A machine whose Disks is no Dropper
// releases no VM.
type Dropper interface {
	// Mark ties the disks held for that generation to the removal of
	// mark, durably, in place of any removal they were tied to before.
	// With none held it does nothing.
	Mark(ctx context.Context, team teamkey.Key, run string, generation int64, mark string) error
	// Drop removes every byte of the disks tied to exactly mark and
	// answers nil once none is left. Disks of that generation tied to
	// another removal or to none are an error and are kept, and no disk
	// of another generation, session or team is touched.
	Drop(ctx context.Context, team teamkey.Key, run string, generation int64, mark string) error
}

// Held is what this machine holds of one session VM, read with the
// engine's lock of the VM held.
type Held struct {
	// Instance names this one VM and its bound disks, and is the same at
	// every read of that VM. No VM made later has it, whatever session,
	// generation or disk names it is made under.
	Instance string
	Booted   bool
	// Stopped says the VM's guest exited and none is saved.
	Stopped bool
	// Wake is the wake count the VM's record stores, and 0 where it
	// stores none.
	Wake uint64
	// State is the VM's state disk, open to read until decide returns,
	// and nil where it has none.
	State *os.File
	// Checkouts is the ID of every checkout the VM has, each once.
	Checkouts []string
}

// Release removes the VM that session run of the team of ctx's link has
// here at exactly generation, once decide has let it, and with it all this
// machine keeps of that generation: the VM, the disks bound to its create,
// the room its start held, its egress list and its recorded generation,
// which is forgotten only while it is still generation. The engine's lock
// of the VM is held from before anything is read until all of it is gone.
// Nothing is started, stopped, thawed or killed.
//
// A session with no VM here, with one of another generation, one that is
// being made, is half made or is running, and one this machine cannot
// read, are errors that change nothing, before decide is asked. decide is
// asked once, with the lock held, and calls nothing of this machine's
// VMs. It answers the mark of the removal, 16 to 128 lower-case
// hexadecimal digits that name the one operation it is: the mark is
// written into the VM's folder before anything goes. decide's error, and
// a mark that is not one, are returned wrapped and change nothing. From
// then every error wraps ErrBegun, and so does a Release that finds a
// removal already begun, which asks nothing: Finish goes on with it.
func (t *Teams) Release(ctx context.Context, run string, generation int64, decide func(Held) (mark string, err error)) error {
	s, sc, engine, disks, err := t.releasing(ctx, run, generation)
	if err != nil {
		return err
	}
	standing := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if recorded := s.gens.get(run); recorded != generation || s.making[run] {
			return fmt.Errorf("session %s has no VM of generation %d that this machine made whole", run, generation)
		}
		return nil
	}
	if err = standing(); err != nil {
		return err
	}
	var mark string
	err = engine.Release(ctx, sc.key(run), func(h vm.Held) (string, error) {
		if left := standing(); left != nil {
			return "", left
		}
		decided, kept := decide(Held{Instance: h.Instance, Booted: h.Booted, Stopped: h.Stopped, Wake: h.Wake, State: h.State, Checkouts: h.Checkouts})
		if kept != nil {
			return "", kept
		}
		mark = decided
		if disks != nil {
			return mark, disks.Mark(ctx, sc.team, run, generation, mark)
		}
		return mark, nil
	}, func() error { return s.gone(ctx, disks, sc.team, run, generation, mark) })
	return begun(err)
}

// Finish goes on with the removal that a Release of session run at
// generation began with mark, and answers nil only once all that Release
// removes is gone. Asked again, it changes nothing. Whatever the session
// has here that does not hold exactly mark, a VM made since or one whose
// removal never began, is an error and is left as it is: a whole VM with
// no mark is removed only by a Release that asks decide again.
func (t *Teams) Finish(ctx context.Context, run string, generation int64, mark string) error {
	s, sc, engine, disks, err := t.releasing(ctx, run, generation)
	if err != nil {
		return err
	}
	return begun(engine.FinishRelease(ctx, sc.key(run), mark, func() error { return s.gone(ctx, disks, sc.team, run, generation, mark) }))
}

func begun(err error) error {
	if errors.Is(err, vm.ErrReleaseBegun) {
		return fmt.Errorf("%w: %w", ErrBegun, err)
	}
	return err
}

// releasing is what a removal of run at generation acts on. disks is nil
// where the machine binds none.
func (t *Teams) releasing(ctx context.Context, run string, generation int64) (s *Service, sc scope, engine Releaser, disks Dropper, err error) {
	if s, sc, err = t.team(ctx); err != nil {
		return nil, scope{}, nil, nil, err
	}
	if !sc.fits(run) || generation < 1 {
		return nil, scope{}, nil, nil, fmt.Errorf("no session %q of generation %d", run, generation)
	}
	engine, ok := t.engine.(Releaser)
	if !ok {
		return nil, scope{}, nil, nil, errors.New("this machine's engine releases no VM")
	}
	t.mu.Lock()
	bound := t.disks
	t.mu.Unlock()
	if bound != nil {
		if disks, ok = bound.(Dropper); !ok {
			return nil, scope{}, nil, nil, errors.New("this machine's disks are not removed with a VM")
		}
	}
	return s, sc, engine, disks, nil
}

// gone forgets what this machine keeps of generation of team's session
// run beside the VM, which the engine has removed and still locks.
func (s *Service) gone(ctx context.Context, disks Dropper, team teamkey.Key, run string, generation int64, mark string) error {
	if disks != nil {
		if err := disks.Drop(ctx, team, run, generation, mark); err != nil {
			return fmt.Errorf("drop the disks of session %s generation %d: %w", run, generation, err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A later create that recorded its own generation keeps its record
	// and its list.
	if s.gens.get(run) != generation || s.making[run] {
		return nil
	}
	if err := s.gens.forget(run); err != nil {
		return err
	}
	s.admit.release(s.start(&hostpb.CallRequest{RunId: run, Generation: generation}))
	s.egress.Remove(run)
	return nil
}
