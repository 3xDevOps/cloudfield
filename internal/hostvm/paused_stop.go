package hostvm

import (
	"context"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
)

type pauseStopper interface {
	ObservePause(context.Context, string, int64) (vm.Pause, error)
	StopPaused(context.Context, string, vm.Pause, func() (func(), error)) (bool, error)
}

// PausedVM is local to the team service that observed it. A zero Since
// means no continuous pause was established.
type PausedVM struct {
	owner *Service
	run   string
	mark  mark
	pause vm.Pause
}

func (p PausedVM) Since() time.Time { return p.pause.Since() }

func (s *Service) ObservePause(ctx context.Context, run string, generation int64) (PausedVM, error) {
	e, ok := s.engine.(scopedEngine)
	if !ok || !s.exact || !e.team.Valid() || !runPattern.MatchString(run) || generation <= 0 {
		return PausedVM{}, nil
	}
	host, ok := e.engine.(pauseStopper)
	if !ok {
		return PausedVM{}, nil
	}
	s.mu.Lock()
	making := s.making[run]
	m := s.gens.mark(run)
	s.mu.Unlock()
	// A journal opened after restart has no local creation mark.
	if making || m.change == 0 || m.generation != generation {
		return PausedVM{}, nil
	}
	p, err := host.ObservePause(ctx, e.key(run), generation)
	if err != nil || p.Since().IsZero() || s.gens.mark(run) != m {
		return PausedVM{}, err
	}
	return PausedVM{s, run, m, p}, nil
}

// StopPaused calls keep under the VM lock. It must read current protection
// within one second, honor cancellation and never reenter the worker.
// Only false with no error permits a stop.
func (s *Service) StopPaused(ctx context.Context, p PausedVM, keep func(context.Context) (bool, error)) (bool, error) {
	if p.owner != s || keep == nil || s.gens.mark(p.run) != p.mark {
		return false, nil
	}
	if err := s.heldRefusal(p.run, "stop"); err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, vm.StopBound)
	defer cancel()
	if s.holds != nil {
		end, err := s.holds.Operation("stop", vm.StopBound)
		if err != nil {
			return false, err
		}
		defer end()
	}
	e := s.engine.(scopedEngine)
	return e.engine.(pauseStopper).StopPaused(ctx, e.key(p.run), p.pause, func() (func(), error) {
		check, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		protected, err := keep(check)
		if err != nil || protected {
			return nil, err
		}
		if err = check.Err(); err != nil {
			return nil, err
		}
		if err = s.heldRefusal(p.run, "stop"); err != nil {
			return nil, err
		}
		s.gens.mu.Lock()
		if check.Err() != nil || s.gens.markLocked(p.run) != p.mark {
			s.gens.mu.Unlock()
			return nil, nil
		}
		return s.gens.mu.Unlock, nil
	})
}
