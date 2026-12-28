package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

const (
	// haltedTakeUps is how many halted session VMs run at once while the
	// server takes them up after a restart.
	haltedTakeUps = 2
	// haltedTakeUpTimeout bounds one take-up, and so how long a wake that
	// arrives during it waits before it reattaches itself.
	haltedTakeUpTimeout = 30 * time.Second
)

// takeUpHalted attaches this server to every open session whose VM the last
// server left halted in memory, so their wakes only run the guest again, as
// under the server that halted them. It runs behind recovery, the session
// asleep latest first: that one is the likeliest to be woken soon. A session
// on a worker is left paused: it is taken up whenever its worker answers,
// and runs again, and is reattached to, only at its own wake.
func (s *Scheduler) takeUpHalted(ctx context.Context) {
	vms, ok := s.cfg.Runtime.(runtime.HaltRuntime)
	if !ok {
		return
	}
	s.mu.Lock()
	var halted []*supervised
	for _, e := range s.runs {
		if e.asleepRunning && e.asleepHalted && !e.asleepHeld && !e.asleepOnWorker && s.heldLocked(e.runID) == nil {
			halted = append(halted, e)
		}
	}
	slices.SortFunc(halted, func(a, b *supervised) int { return b.asleepSince.Compare(a.asleepSince) })
	s.mu.Unlock()
	var g errgroup.Group
	g.SetLimit(haltedTakeUps)
	for _, entry := range halted {
		g.Go(func() error {
			if ctx.Err() != nil {
				return nil
			}
			timed, cancel := context.WithTimeout(runtime.WithParts(runtime.WithSteps(ctx)), haltedTakeUpTimeout)
			defer cancel()
			working, err := s.takeUpHaltedRun(timed, entry, vms)
			if err != nil {
				slog.Warn("scheduler: take up a halted session VM", "run", entry.runID, "error", err)
			}
			if working {
				if err := s.WakeRun(context.WithValue(ctx, autoWake{}, true), entry.runID, ""); err != nil {
					slog.Warn("scheduler: wake a halted session whose agent works", "run", entry.runID, "error", err)
				}
			}
			return nil
		})
	}
	_ = g.Wait()
}

// takeUpHaltedRun runs entry's halted VM for as long as it takes to reattach
// to its agent, and halts it again. The session stays asleep and paused
// throughout, since when it was, so nothing else reaches into the guest
// while it runs, and nothing is published or noted. The diff watch is left
// to the wake: one started on a guest about to halt can find it halted and
// stay in its retry delay past the wake. A wake that arrives meanwhile
// waits for the lifecycle lock and then finds the VM held; one already
// waiting is left to reattach itself. A take-up that fails lets go of what
// it attached, and the VM stays as recovery left it. working is set when
// the agent took up work of its own while the guest ran, which nothing
// would run the VM again for.
func (s *Scheduler) takeUpHaltedRun(ctx context.Context, entry *supervised, vms runtime.HaltRuntime) (working bool, err error) {
	if err = entry.lockLifecycle(ctx); err != nil {
		return false, err
	}
	defer entry.lifecycleMu.Unlock()
	s.mu.Lock()
	cid := entry.containerID
	acpDriven, enhanced, card := entry.acp && !entry.appServer, entry.acp && entry.launchMode == domain.LaunchACP, entry.asleepCard
	if s.runs[entry.runID] != entry || !entry.asleepRunning || !entry.asleepHalted || entry.asleepHeld || entry.sleeping || entry.waking != nil ||
		entry.memorySaving > 0 || entry.memorySaved > 0 || entry.killRequested || entry.finalizing || s.guestsNeeded[cid] > 0 || s.heldLocked(entry.runID) != nil ||
		// A sandbox planned with the whole home never runs again once
		// scoped sessions are on: the sleep sweep releases it.
		s.cfg.ScopedSessions && !entry.scoped {
		s.mu.Unlock()
		return false, nil
	}
	s.mu.Unlock()
	if s.vmFrozen(cid) {
		return false, nil
	}
	// The guest runs again only on files that hold no pack it must not
	// read; one whose files cannot be set right stays halted.
	if err = s.clearForeignPack(ctx, entry); err != nil {
		return false, err
	}
	defer s.needGuest(cid)()
	cpu := s.markCPU(ctx, cid)
	err = vms.Unhalt(ctx, cid)
	if errors.Is(err, runtime.ErrHaltPending) {
		// A resume may have landed just as the take-up timed out.
		check, cancel := context.WithTimeout(context.WithoutCancel(ctx), acpStopGrace)
		defer cancel()
		halted := s.runHalted(check, entry.runID)
		s.mu.Lock()
		entry.asleepHalted = halted
		s.mu.Unlock()
		return false, err
	}
	runtime.Step(ctx, "resume")
	if err == nil {
		if acpDriven {
			err = s.acp.openRestored(ctx, entry, openTakeUp)
		}
		runtime.Step(ctx, "reattach")
	}
	// A request the sleep kept is pending again only once the guest, which
	// halts next, has sent it again.
	if sess := s.acp.session(entry.runID); err == nil && sess != nil && card {
		select {
		case <-sess.Replayed():
		case <-ctx.Done():
			err = fmt.Errorf("wait for the agent's unanswered requests: %w", ctx.Err())
		}
	}
	haltErr := vms.Halt(context.WithoutCancel(ctx), cid)
	runtime.Step(ctx, "halt")
	// An unanswered closing pause still has a live attachment. Keep
	// it for the wake, just as when a turn races the original halt.
	pending := err == nil && errors.Is(haltErr, runtime.ErrHaltPending)
	halted := haltErr == nil || pending && s.runHalted(ctx, entry.runID)
	err = errors.Join(err, haltErr)
	s.mu.Lock()
	entry.asleepHalted, entry.asleepHeld = halted, err == nil || pending
	since := entry.asleepSince
	s.mu.Unlock()
	if err != nil && !pending {
		// A wake that found the agent's session still open would stop the
		// agent to open it anew.
		letGoCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), acpStopGrace)
		defer cancel()
		return false, s.whileLettingGo(letGoCtx, entry, func() error { return err })
	}
	s.startSupervision(entry)
	runtime.LogSteps(ctx, "scheduler: take-up steps", append([]any{"run", entry.runID}, cpuAttrs(ctx, cpu)...)...)
	working = s.sessionFacts(entry.runID, enhanced, true, idleFacts{}).busy != ""
	if pending && working {
		s.goMove(func() { s.wakeRacingTurn(entry, since) })
		return false, err
	}
	return working, err
}
