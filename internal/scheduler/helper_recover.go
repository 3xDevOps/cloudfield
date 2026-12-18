package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// runsHelpersLocked reports a session whose VM answers and is not on its
// way out, so a helper can start or go on beside it. The caller holds
// Scheduler.mu.
func (e *supervised) runsHelpersLocked() bool {
	return e.containerID != "" && !e.gone && !e.paused && !e.asleep() && !e.endingLocked() &&
		(e.status == domain.RunRunning || e.status == domain.RunNeedsAttention)
}

// holdHelperLocked records run as a helper beside e. The caller holds
// Scheduler.mu.
func (e *supervised) holdHelperLocked(run domain.RunID) {
	if e.helpers == nil {
		e.helpers = map[domain.RunID]struct{}{}
	}
	e.helpers[run] = struct{}{}
}

// countHelpers gives each session a server took up the helpers the stored
// places say run beside it.
func (s *Scheduler) countHelpers(ctx context.Context) {
	if s.cfg.HelperSlots == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Read under the lock, which the end of a helper takes after it wrote
	// the place as removed.
	slots, err := s.cfg.HelperSlots.LiveHelperSlots(ctx)
	if err != nil {
		slog.Warn("scheduler: recovery: list the subsessions beside sessions", "error", err)
		return
	}
	for _, slot := range slots {
		if host := s.runs[slot.Host]; host != nil {
			host.holdHelperLocked(slot.Run)
		}
	}
}

// nameHelperHost completes sc, the record of run, with the session run is
// a helper beside where the record does not say: a server from before the
// record held it placed that helper.
func (s *Scheduler) nameHelperHost(ctx context.Context, run domain.RunID, sc *sidecar) {
	if sc.HelperHost != "" || sc.ContainerID == "" || s.cfg.HelperSlots == nil {
		return
	}
	slot, err := s.cfg.HelperSlots.GetHelperSlot(ctx, run)
	if err != nil || slot.State == store.HelperRemoved {
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			slog.Warn("scheduler: recovery: read whether a session runs beside another", "run", run, "error", err)
		}
		return
	}
	sc.HelperHost = slot.Host
	if err = s.writeSidecar(*sc); err != nil {
		slog.Warn("scheduler: recovery: record the session a subsession runs beside", "run", run, "error", err)
	}
}

// recoverHelper takes up r, which the last server left running as a helper
// beside its session, from its record sc: it links the helper's sockets
// again and goes on with the agent its keeper kept. A helper it cannot
// take up ends as interrupted, by the end that parks its work.
func (s *Scheduler) recoverHelper(ctx context.Context, r *domain.Run, sc sidecar) {
	cid := runtime.ID(sc.ContainerID)
	s.mu.Lock()
	var hostVM runtime.ID
	if host := s.runs[sc.HelperHost]; host != nil {
		hostVM = host.containerID
	}
	s.mu.Unlock()
	defer s.needGuest(hostVM)()
	entry, admitted := s.admitRecoveryAttachment(ctx, r, cid)
	if !admitted {
		return
	}
	defer entry.lifecycleMu.Unlock()
	err := s.attachHelper(ctx, entry, sc)
	if err == nil {
		s.startSupervision(entry)
		s.syncWoken(ctx, entry)
		if sc.KillRequested {
			if err = s.cfg.Runtime.Stop(ctx, cid, s.cfg.StopGrace); err != nil {
				slog.Warn("scheduler: re-issue persisted kill during recovery", "run", r.ID, "error", err)
			}
		}
		return
	}
	if ctx.Err() != nil {
		return
	}
	slog.Warn("scheduler: recovery: subsession beside its session not taken up", "run", r.ID, "session", sc.HelperHost, "error", err)
	if _, err = s.startEnd(entry, endIntent{Outcome: domain.RunInterrupted, Reason: "server restarted", Prefix: commitPrefix(domain.RunInterrupted)}, nil); err != nil {
		slog.Warn("scheduler: recovery: end a subsession that was not taken up", "run", r.ID, "error", err)
	}
}

// attachHelper reaches the helper entry's record names again, where its
// place is one a start finished and its session's VM answers.
func (s *Scheduler) attachHelper(ctx context.Context, entry *supervised, sc sidecar) error {
	hr := s.cfg.Helpers
	if hr == nil || s.cfg.HelperSlots == nil {
		return errors.New("this server runs no subsession beside its session")
	}
	slot, err := s.cfg.HelperSlots.GetHelperSlot(ctx, entry.runID)
	if err != nil {
		return fmt.Errorf("read its place: %w", err)
	}
	ref := guest.HelperRef{Run: string(slot.Run), Generation: slot.Generation, Incarnation: slot.Incarnation}
	if slot.State != store.HelperPlaced || hr.HelperID(slot.Host, ref) != entry.containerID {
		return fmt.Errorf("its place is %s, for life %s", slot.State, slot.Incarnation)
	}
	kept, err := hr.HelperEnvKept(entry.containerID)
	if err != nil {
		return fmt.Errorf("read whether its environment is kept: %w", err)
	}
	if !kept || len(sc.HelperLinks) == 0 {
		// No process starts in a helper without its environment, so its
		// end commits nothing: the place says so, and the end parks what
		// the helper committed.
		if err = s.cfg.HelperSlots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperEnding, time.Now().UTC(), store.HelperPlaced); err != nil {
			return err
		}
		return errors.New("the server that placed it kept no record of its environment or its sockets")
	}
	s.mu.Lock()
	host := s.runs[slot.Host]
	up := host != nil && host.runsHelpersLocked()
	s.mu.Unlock()
	if !up {
		return fmt.Errorf("session %s, which it runs beside, is not running", slot.Host)
	}
	if err = hr.LinkHelperSockets(slot.Host, sc.HelperLinks); err != nil {
		return fmt.Errorf("link its sockets: %w", err)
	}
	att, err := s.cfg.Runtime.Attach(ctx, entry.containerID)
	if err != nil {
		return fmt.Errorf("attach: %w", err)
	}
	if err = s.resumeRecoveredAgent(ctx, entry, att); err != nil {
		_ = att.Close()
		return err
	}
	return nil
}

// endLeftHelper ends the helper of run, whose launch the last server did
// not finish, so that its place is free. It leaves the helper's tree behind
// only when the guest says the helper's main process never started: no
// process of it ran then. A helper it cannot end keeps its place until its
// session ends.
func (s *Scheduler) endLeftHelper(ctx context.Context, run domain.RunID) {
	if s.cfg.HelperSlots == nil {
		return
	}
	slot, err := s.cfg.HelperSlots.GetHelperSlot(ctx, run)
	if errors.Is(err, store.ErrNotFound) || err == nil && slot.State == store.HelperRemoved {
		return
	}
	if err == nil {
		commit := commitPrefix(domain.RunInterrupted) + "subsession " + string(run)
		if hr := s.cfg.Helpers; hr != nil {
			ref := guest.HelperRef{Run: string(slot.Run), Generation: slot.Generation, Incarnation: slot.Incarnation}
			bounded, cancel := context.WithTimeout(ctx, defaultHelperLimits.Quiesce)
			ran, ranErr := hr.HelperMainRan(bounded, hr.HelperID(slot.Host, ref))
			cancel()
			if ranErr == nil && !ran {
				commit = ""
			}
		}
		_, _, err = s.endHelper(ctx, run, commit)
	}
	if err != nil {
		slog.Warn("scheduler: recovery: end a subsession that did not start beside its session", "run", run, "error", err)
	}
}
