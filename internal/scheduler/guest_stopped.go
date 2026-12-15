package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// guestUnusableAfter is how long every sleep probe of a session VM must find
// no shell in its guest before the VM is stopped, its disks kept.
const guestUnusableAfter = 10 * time.Minute

var errGuestCannotStart = errors.New("the guest could not start a program")

const (
	guestStoppedReason = domain.GuestStoppedReasonPrefix + "Cloudfield could not start a program in it since %s. Its disks are kept; a message or Resume starts it again from its disk."
	guestStoppedNote   = "Stopped this session's VM: since %s, Cloudfield could not start a program in it. Its disks, checkout and files are kept; the processes it ran have stopped. A message or Resume starts it again from its disk. The last error: %v"
)

// agentNotOpen is what keeps an Enhanced session with no agent session awake.
const agentNotOpen = "the agent session is not open"

// sleepFacts is sessionFacts for the sleep, but for a VM held awake only by
// an agent session that is not open: then it is idle, so the sleep probes its
// guest, and agentClosed is set, which keeps the VM awake unless the guest is
// unusable.
func (s *Scheduler) sleepFacts(run domain.RunID, enhanced, saving bool, f idleFacts) (session idleFacts, agentClosed bool) {
	session = s.sessionFacts(run, enhanced, saving, f)
	if saving && session.busy == agentNotOpen {
		session.busy = ""
		return session, true
	}
	return session, false
}

// noteGuestProbe records the answer of a probe of entry's VM: any answer but
// a failed start in its guest starts the count of failures over.
func (s *Scheduler) noteGuestProbe(entry *supervised, probeErr error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case !errors.Is(probeErr, errGuestCannotStart):
		entry.guestFailingSince = time.Time{}
	case entry.guestFailingSince.IsZero():
		entry.guestFailingSince = time.Now().UTC()
	}
}

// guestUnusable reports since when every probe of entry's VM failed to start
// in its guest, once that has lasted guestUnusableAfter.
func (s *Scheduler) guestUnusable(entry *supervised) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	since := entry.guestFailingSince
	return since, !since.IsZero() && time.Since(since) >= guestUnusableAfter
}

// stopUnusable stops entry's VM, whose guest has started no program since
// since, keeping its disks, and puts the session in its owner's Needs you.
// Caller holds entry.lifecycleMu and marked the run asleep.
func (s *Scheduler) stopUnusable(ctx context.Context, entry *supervised, since time.Time, cause error) error {
	at := since.Format("2006-01-02 15:04 MST")
	if err := s.stopVMKeepingDisks(ctx, entry, "which could not start a program", fmt.Sprintf(guestStoppedNote, at, cause)); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry.guestFailingSince = time.Time{}
	if s.runs[entry.runID] != entry {
		return nil
	}
	if err := s.transitionLocked(ctx, entry.runID, entry.workspaceID, entry.status, domain.RunNeedsAttention, fmt.Sprintf(guestStoppedReason, at), ""); err != nil {
		return fmt.Errorf("show that the session's VM was stopped: %w", err)
	}
	return nil
}

// clearGuestStoppedLocked takes a session whose stopped VM a wake started
// again off the stop's reason. The caller holds s.mu.
func (s *Scheduler) clearGuestStoppedLocked(ctx context.Context, entry *supervised) {
	if !strings.HasPrefix(entry.reason, domain.GuestStoppedReasonPrefix) {
		return
	}
	if err := s.transitionLocked(ctx, entry.runID, entry.workspaceID, entry.status, domain.RunNeedsAttention, entry.askedReason(), ""); err != nil {
		slog.Warn("scheduler: take a woken session off its stopped VM's reason", "run", entry.runID, "error", err)
	}
}
