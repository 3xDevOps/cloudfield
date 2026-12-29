package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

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
		slog.Info("scheduler: recovery: taking up the subsession beside its session", "run", r.ID, "session", sc.HelperHost)
		s.startSupervision(entry)
		s.syncWoken(ctx, entry)
		s.mu.Lock()
		report, reason := entry.idleReportID, entry.idleReason
		// The last server may have stopped between a write of the session
		// directory and the guest's call.
		entry.helper.filesChanged, entry.helper.filesPlaced = true, true
		s.sendHelperFilesLocked(entry)
		s.mu.Unlock()
		if report != "" && reportedIdleReason(reason) && s.superCtx.Err() == nil {
			// The last server may have stopped before it published this
			// report's work. A publish made twice changes nothing.
			outcome := domain.RunFailed
			if reason == reportedSuccessReason {
				outcome = domain.RunCompleted
			}
			s.wg.Add(1)
			go s.publishReportedHelper(entry, report, outcome)
		}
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
	s.mu.Lock()
	entry.helper.ref = ref
	s.mu.Unlock()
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
	// A publish the last server did not finish left the helper held still.
	// A guest that does not answer in the time an end gives it holds no
	// server's start. A helper its record reads as paused is frozen
	// instead: the guest keeps a freeze only until its VM's next boot.
	s.mu.Lock()
	paused := entry.paused
	s.mu.Unlock()
	reach, cancel := context.WithTimeout(ctx, defaultHelperLimits.Reach)
	g, err := hr.HelperGuest(reach, slot.Host)
	cancel()
	if err == nil {
		thaw, cancel := context.WithTimeout(ctx, defaultHelperLimits.Thaw)
		err = g.FreezeHelper(thaw, ref, paused)
		cancel()
	}
	switch {
	case err != nil && paused:
		return fmt.Errorf("hold it still, as it was paused: %w", err)
	case err != nil:
		return fmt.Errorf("let it run on: %w", err)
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
