package scheduler

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// UpdateTicker is the poll loop's view of the server self-update service
// (*serverupdate.Service). Tick is called once per poll interval; a
// pending update applies at the first idle moment and does not return -
// the process re-executes on the new binary. The service reads Busy for
// itself, so a poll with nothing pending costs one row read. Waiting
// reports a pending update that applies at this poll.
type UpdateTicker interface {
	Tick(ctx context.Context)
	Waiting(ctx context.Context) bool
}

// UseUpdates attaches the self-update service to the poll loop. It is
// called once during assembly; leaving it unset means a scheduled update
// simply waits.
func (s *Scheduler) UseUpdates(t UpdateTicker) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.updates = t
}

// tickUpdates gives the self-update service its turn. It rides the
// stall-detection poll rather than adding a ticker of its own, so
// `--poll-interval` is the one knob for how promptly a scheduled update
// lands.
func (s *Scheduler) tickUpdates(ctx context.Context) {
	s.mu.Lock()
	t := s.updates
	s.mu.Unlock()
	if t == nil {
		return
	}
	t.Tick(ctx)
}

// Busy reports what this server is doing, which is what a scheduled
// self-update waits for. Restarting is safe for the runs and terminal
// containers either way - the scheduler reattaches to live containers on
// boot - but it drops the streams of anyone attached, so live interactive
// terminal attaches hold the update back too.
//
// A paused run is frozen. It survives restart like any other container but
// has nothing running inside it, so it does not hold a deployment back.
// Neither does a session with no sandbox, which counts with the paused ones;
// one whose sandbox is being built holds it back as a start does.
// A live needs-attention run is conservatively working: its agent can
// resume, and its container and PTY remain available. Completed runs are
// runtime-terminal and are absent from the active list.
//
// A store read that fails reports Unknown, which is never idle: an unknown
// answer must not be the one that decides to restart.
func (s *Scheduler) Busy(ctx context.Context) domain.ServerBusy {
	out := s.working(ctx)
	select {
	case s.capacityGate <- struct{}{}:
		out.Starting = max(out.Starting, s.admittedStarts())
		<-s.capacityGate
	case <-ctx.Done():
		out.Unknown = true
	case <-time.After(time.Second):
		// Admission is measuring for something: a launch or a wake.
		out.Starting = max(out.Starting, 1)
	}
	return out
}

// admittedStarts counts the starts that hold an admission. A launch holds
// its own from before its session exists until its agent has started, an
// Enhanced one past the status running; a wake, a boot, a reopened session
// and a move to another account hold one the same way. A woken VM's claim
// that only waits for its memory to load back is no start. Caller holds
// capacityGate.
func (s *Scheduler) admittedStarts() int {
	n := 0
	for _, c := range s.memoryClaims {
		if !c.released {
			n++
		}
	}
	return n
}

// ErrServerUpdating refuses a start that arrives once a server update is
// committed: the restart would cut it. It is ErrCapacityUnknown to everything
// that waits or tries again on a capacity refusal, so a launch that may wait
// for room starts by itself on the updated server.
var ErrServerUpdating error = updatingError{}

type updatingError struct{}

func (updatingError) Error() string {
	return "scheduler: the server is restarting for an update, so nothing starts until it is back; try again in a minute"
}

func (updatingError) Is(target error) bool { return target == ErrCapacityUnknown }

// CloseStarts refuses every start from now on with ErrServerUpdating and
// returns what the server is doing and what admits starts again. Without
// force it closes nothing and returns no reopen while a start holds its
// admission or the answer is unknown, so the caller applies its update only
// when the restart cuts no start; with force it closes whatever is starting,
// and the caller waits for those starts.
func (s *Scheduler) CloseStarts(ctx context.Context, force bool) (domain.ServerBusy, func()) {
	var measuring <-chan time.Time
	if !force {
		measuring = time.After(time.Second)
	}
	select {
	case s.capacityGate <- struct{}{}:
	case <-ctx.Done():
		return domain.ServerBusy{Unknown: true}, nil
	case <-measuring:
		out := s.working(ctx)
		out.Starting = max(out.Starting, 1)
		return out, nil
	}
	defer func() { <-s.capacityGate }()
	out := s.working(ctx)
	out.Starting = max(out.Starting, s.admittedStarts())
	if !force && (out.Unknown || out.Starting > 0) {
		return out, nil
	}
	return out, s.closeStartsLocked()
}

// closeStartsLocked refuses every start and returns what takes that
// refusal back, once; starts are admitted again when every closure has
// been taken back. The caller holds capacityGate.
func (s *Scheduler) closeStartsLocked() func() {
	s.startsClosed++
	return sync.OnceFunc(func() {
		s.capacityGate <- struct{}{}
		s.startsClosed--
		<-s.capacityGate
	})
}

// admitStart admits a start that takes no room of its own: a closed session
// reopened in its container, or a launch given its member's spare session.
func (s *Scheduler) admitStart(ctx context.Context) (func(), error) {
	select {
	case s.capacityGate <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-s.capacityGate }()
	if err := s.checkCompute(); err != nil {
		return nil, err
	}
	if s.startsClosed > 0 {
		return nil, ErrServerUpdating
	}
	claim := &memoryClaim{}
	s.memoryClaims = append(s.memoryClaims, claim)
	return func() {
		s.capacityGate <- struct{}{}
		s.releaseClaim(claim)
		<-s.capacityGate
	}, nil
}

// working reports the sessions and terminals of Busy, without the starts
// that hold an admission.
func (s *Scheduler) working(ctx context.Context) domain.ServerBusy {
	active, err := s.cfg.Store.ListActiveRuns(ctx)
	if err != nil {
		slog.Warn("scheduler: read active runs for the idle check", "error", err)
		return domain.ServerBusy{Unknown: true}
	}
	out := domain.ServerBusy{}
	s.mu.Lock()
	out.Shells = s.shells
	for _, r := range active {
		switch {
		case r.Spare:
		case s.runs[r.ID] != nil && (s.runs[r.ID].paused || s.runs[r.ID].noSandbox() && s.runs[r.ID].starting == nil):
			out.Paused++
		default:
			out.Runs++
			if r.Status == domain.RunQueued || r.Status == domain.RunProvisioning {
				out.Starting++
			}
		}
	}
	s.mu.Unlock()
	return out
}

// HoldShell counts one live interactive terminal attach for the idle
// check and returns its release. A restart is safe for the terminal
// container itself (it is re-adopted on boot), but it drops the attached
// stream under the person typing into it, so a scheduled update waits.
func (s *Scheduler) HoldShell() func() {
	return s.holdShell()
}

// holdShell counts one open interactive shell for the idle check and
// returns its release.
func (s *Scheduler) holdShell() func() {
	s.mu.Lock()
	s.shells++
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.shells--
		s.mu.Unlock()
	}
}
