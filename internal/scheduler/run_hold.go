package scheduler

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// runHold keeps a run to one path at a time. A capture job holds the run
// it boots from before it starts until it has recorded its outcome and
// stopped the VM, so no other path touches that run's VM, checkout,
// sidecar or history meanwhile. Lock order: a run's lifecycleMu, then its
// hold, then Scheduler.mu; a path that holds a run's hold never waits for
// its lifecycleMu.
type runHold struct {
	// Guarded by Scheduler.mu. refs counts the path that took the hold and
	// the capture job it started, which outlives that path. changed closes,
	// and is replaced, when the hold is let go or job is set.
	refs    int
	job     *captureJob
	changed chan struct{}
}

// holdToken is one path's hold of a run, which its context carries, so a
// call it makes on the same run holds it already.
type holdToken struct {
	hold     *runHold
	released bool
}

type holdKey domain.RunID

type answerKey struct{}

// answering gives ctx the time by which a call a person waits for answers:
// captureAnswer from now, unless a caller set it earlier. A wake and a
// capture job it waits for end their wait there.
func (s *Scheduler) answering(ctx context.Context) context.Context {
	if _, ok := ctx.Value(answerKey{}).(time.Time); ok {
		return ctx
	}
	return context.WithValue(ctx, answerKey{}, time.Now().Add(s.cfg.captureAnswer))
}

// answerBy is when a caller with ctx stops waiting for job: job's answerBy,
// or the time ctx's call answers by when that is earlier.
func answerBy(ctx context.Context, job *captureJob) time.Time {
	if at, ok := ctx.Value(answerKey{}).(time.Time); ok && at.Before(job.answerBy) {
		return at
	}
	return job.answerBy
}

func heldToken(ctx context.Context, run domain.RunID) *holdToken {
	tok, _ := ctx.Value(holdKey(run)).(*holdToken)
	return tok
}

// holdRun holds run for the caller until release, returning the context
// that carries the hold. A caller whose ctx holds run already gets ctx
// back. While a capture job holds run it waits until answerBy, then
// answers what the job does; otherwise until ctx ends.
func (s *Scheduler) holdRun(ctx context.Context, run domain.RunID) (context.Context, func(), error) {
	for {
		held, release, changed, job := s.takeHold(ctx, run)
		if held != nil {
			return held, release, nil
		}
		if err := s.waitHold(ctx, run, changed, job); err != nil {
			return nil, nil, err
		}
	}
}

// waitHold waits for run's hold to change, or, while job holds it, until
// the caller's answerBy, then answers what job does.
func (s *Scheduler) waitHold(ctx context.Context, run domain.RunID, changed <-chan struct{}, job *captureJob) error {
	var limit <-chan time.Time
	if job != nil {
		timer := time.NewTimer(time.Until(answerBy(ctx, job)))
		defer timer.Stop()
		limit = timer.C
	}
	select {
	case <-changed:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait for another operation on session %s to finish: %w", run, ctx.Err())
	case <-limit:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.captureJobWaitLocked(job, fmt.Errorf("scheduler: session %s: %w", run, guest.ErrVMNotRunning))
}

// tryHoldRun is holdRun for a background path, which leaves a held run
// for its next pass instead of waiting.
func (s *Scheduler) tryHoldRun(ctx context.Context, run domain.RunID) (context.Context, func(), bool) {
	held, release, _, _ := s.takeHold(ctx, run)
	return held, release, held != nil
}

// takeHold holds run for ctx's caller if it can now. Otherwise held is nil,
// and changed and job are what to wait for.
func (s *Scheduler) takeHold(ctx context.Context, run domain.RunID) (held context.Context, release func(), changed <-chan struct{}, job *captureJob) {
	// Only a runtime that boots VMs to capture them runs capture jobs.
	if _, ok := s.cfg.Runtime.(runtime.CaptureRuntime); !ok {
		return ctx, func() {}, nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if tok := heldToken(ctx, run); tok != nil && !tok.released {
		return ctx, func() {}, nil, nil
	}
	h := s.holds[run]
	if h == nil {
		if s.holds == nil {
			s.holds = make(map[domain.RunID]*runHold)
		}
		h = &runHold{changed: make(chan struct{})}
		s.holds[run] = h
	}
	if h.refs > 0 {
		return nil, nil, h.changed, h.job
	}
	h.refs = 1
	tok := &holdToken{hold: h}
	return context.WithValue(ctx, holdKey(run), tok), sync.OnceFunc(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		tok.released = true
		s.letGoLocked(run, h)
	}), nil, nil
}

// letGoLocked drops one reference to run's hold h. Caller holds s.mu.
func (s *Scheduler) letGoLocked(run domain.RunID, h *runHold) {
	h.refs--
	if h.refs == 0 && s.holds[run] == h {
		delete(s.holds, run)
	}
	close(h.changed)
	h.changed = make(chan struct{})
}

// captureJobRunningLocked reports that a capture job holds run. Caller
// holds s.mu.
func (s *Scheduler) captureJobRunningLocked(run domain.RunID) bool {
	h := s.holds[run]
	return h != nil && h.job != nil
}
