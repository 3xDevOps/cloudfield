package hostvm

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
)

// Exporter is the part of *vm.Host that reads a VM's state disk for a copy
// kept elsewhere. An engine without it exports no VM.
type Exporter interface {
	ExportStopped(ctx context.Context, key string, visit func(vm.Exported) error) error
	ExportFinished(ctx context.Context, key string, wake uint64, allow func(vm.Held) error, visit func(vm.Exported) error) error
	CloneState(ctx context.Context, key string, frozen bool) (vm.Exported, error)
}

var _ Exporter = (*vm.Host)(nil)

type quiescedExporter interface {
	ExportQuiesced(context.Context, string, uint64, func(vm.Held) error, func(vm.Exported) error) error
}

var _ quiescedExporter = (*vm.Host)(nil)

// Exported is one session VM as an export reads it.
type Exported struct {
	Held
	// Clean says the stopped guest powered off with every write it made
	// on its disks.
	Clean bool
	// Frozen says State is a clone taken while a pause held the session's
	// processes frozen, after the guest wrote out its data.
	Frozen bool
}

// ExportStopped has visit read the VM that session run of the team of
// ctx's link has here at exactly generation, while that VM is not running.
// The engine's lock of the VM is held from before anything is read until
// visit has returned, and nothing is changed: the VM, its disks, its
// generation and its wake are as they were, and no removal begins. visit
// calls nothing of this machine's VMs.
//
// A session with no VM here, with one of another generation, one that is
// being made, is half made, is running or has a removal begun, and one
// this machine cannot read, are errors, before visit is asked.
func (t *Teams) ExportStopped(ctx context.Context, run string, generation int64, visit func(Exported) error) error {
	s, sc, engine, err := t.exporting(ctx, run, generation)
	if err != nil {
		return err
	}
	if err = s.standing(run, generation); err != nil {
		return err
	}
	return engine.ExportStopped(ctx, sc.key(run), func(e vm.Exported) error {
		if left := s.standing(run, generation); left != nil {
			return left
		}
		return visit(sc.exported(e))
	})
}

// ExportFinished is ExportStopped for a session whose work on its
// checkout was done at wake: a VM of exactly generation, at exactly that
// wake, whose main process exited, and whose unit stays up for that work,
// is powered off first, as vm.Host.ExportFinished does it, under the same
// hold of the engine's lock.
//
// With that lock held, and before anything is done, the machine's record
// of the generation is read again and allow is asked of the VM as it was
// read, with no disk open: either's error leaves the VM as it is. A VM
// whose main process runs is refused and left running, and no VM of
// another generation or another wake, or one that is being made, is
// touched.
func (t *Teams) ExportFinished(ctx context.Context, run string, generation int64, wake uint64, allow func(Exported) error, visit func(Exported) error) error {
	return t.finishExport(ctx, run, generation, wake, false, allow, visit)
}

// ExportQuiesced requires the caller's acknowledged pause and completed
// checkout at this wake. Only an engine that can stop the paused session
// without resuming it may serve this request.
func (t *Teams) ExportQuiesced(ctx context.Context, run string, generation int64, wake uint64, allow func(Exported) error, visit func(Exported) error) error {
	return t.finishExport(ctx, run, generation, wake, true, allow, visit)
}

func (t *Teams) finishExport(ctx context.Context, run string, generation int64, wake uint64, paused bool, allow func(Exported) error, visit func(Exported) error) error {
	s, sc, engine, err := t.exporting(ctx, run, generation)
	if err != nil {
		return err
	}
	if allow == nil || wake == 0 || (paused && visit == nil) {
		return errors.New("a finished export names the wake the session's work was done at, and is allowed by its caller")
	}
	export := engine.ExportFinished
	if paused {
		q, ok := engine.(quiescedExporter)
		if !ok {
			return errors.New("this machine's engine exports no paused session")
		}
		export = q.ExportQuiesced
	}
	if err = s.standing(run, generation); err != nil {
		return err
	}
	return export(ctx, sc.key(run), wake, func(h vm.Held) error {
		if left := s.standing(run, generation); left != nil {
			return left
		}
		return allow(sc.exported(vm.Exported{Held: h}))
	}, func(e vm.Exported) error {
		if left := s.standing(run, generation); left != nil {
			return left
		}
		return visit(sc.exported(e))
	})
}

// CloneState is a clone of the state disk of the running VM that session
// run of the team of ctx's link has here at exactly generation, as
// vm.Host.CloneState takes it: of a session a pause froze where frozen is
// set, and then only once its guest has written out its data. The engine's
// lock of the VM is held while the clone is taken and not after. State is
// the clone, which the caller closes.
func (t *Teams) CloneState(ctx context.Context, run string, generation int64, frozen bool) (Exported, error) {
	s, sc, engine, err := t.exporting(ctx, run, generation)
	if err != nil {
		return Exported{}, err
	}
	if err = s.standing(run, generation); err != nil {
		return Exported{}, err
	}
	e, err := engine.CloneState(ctx, sc.key(run), frozen)
	if err != nil {
		return Exported{}, err
	}
	// A VM made since under the same name is of another generation.
	if err = s.standing(run, generation); err != nil {
		_ = e.State.Close()
		return Exported{}, err
	}
	return sc.exported(e), nil
}

// exporting is what an export of run at generation reads.
func (t *Teams) exporting(ctx context.Context, run string, generation int64) (*Service, scope, Exporter, error) {
	s, sc, err := t.team(ctx)
	if err != nil {
		return nil, scope{}, nil, err
	}
	if !sc.fits(run) || generation < 1 {
		return nil, scope{}, nil, fmt.Errorf("no session %q of generation %d", run, generation)
	}
	engine, ok := t.engine.(Exporter)
	if !ok {
		return nil, scope{}, nil, errors.New("this machine's engine exports no VM")
	}
	return s, sc, engine, nil
}

// standing is nil while this machine records generation as the one it
// made run's VM whole at.
func (s *Service) standing(run string, generation int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if recorded := s.gens.get(run); recorded != generation || s.making[run] {
		return fmt.Errorf("session %s has no VM of generation %d that this machine made whole", run, generation)
	}
	return nil
}

// exported is e under the session's own name for each checkout this
// machine keeps under the team's name for it, as Release gives them.
func (sc scope) exported(e vm.Exported) Exported {
	checkouts := make([]string, len(e.Checkouts))
	for i, key := range e.Checkouts {
		checkouts[i] = key
		if session, own := sc.run(key); own {
			checkouts[i] = session
		}
	}
	return Exported{
		Held:  Held{Instance: e.Instance, Booted: e.Booted, Stopped: e.Stopped, Wake: e.Wake, State: e.State, Checkouts: checkouts},
		Clean: e.Clean, Frozen: e.Frozen,
	}
}
