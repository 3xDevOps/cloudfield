package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// helperFilesLimit bounds one try to give a helper its session
	// directory.
	helperFilesLimit = 10 * time.Second
	// helperFilesRetry is the wait before a try that failed is made again,
	// doubled after each failure up to helperFilesRetryMax.
	helperFilesRetry    = time.Second
	helperFilesRetryMax = 30 * time.Second
)

// helperFilesChanged notes that run's session directory was written. A
// helper reads a copy of it in its session's VM, which the guest is given
// again; any other run reads the directory itself.
func (s *Scheduler) helperFilesChanged(run domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[run]; entry != nil && entry.helper != nil {
		entry.helper.filesChanged = true
		s.sendHelperFilesLocked(entry)
	}
}

// sendHelperFilesLocked has the guest given the session directory of
// entry, a placed helper whose directory changed, unless that is under way.
// The caller holds Scheduler.mu.
func (s *Scheduler) sendHelperFilesLocked(entry *supervised) {
	sb := entry.helper
	if !sb.filesChanged || !sb.filesPlaced || sb.filesSending || s.superCtx.Err() != nil {
		return
	}
	sb.filesSending = true
	s.wg.Add(1)
	go s.sendHelperFiles(entry, sb)
}

// sendHelperFiles gives the guest the session directory of entry's helper
// sb until the guest has it as it stands: one call at a time, each with
// the whole directory, so the last write is the one the helper ends with.
// It ends when the helper's place is removed, its session's VM is gone or
// the scheduler stops.
func (s *Scheduler) sendHelperFiles(entry *supervised, sb *helperSandbox) {
	defer s.wg.Done()
	wait := helperFilesRetry
	for {
		s.mu.Lock()
		host := s.runs[sb.host]
		up := host != nil && !host.gone && host.containerID != "" && !host.status.Terminal()
		if !sb.filesChanged || !up || entry.coordDir == "" || entry.helper != sb || s.runs[entry.runID] != entry || s.superCtx.Err() != nil {
			sb.filesSending = false
			s.mu.Unlock()
			return
		}
		sb.filesChanged = false
		ref, dir := sb.ref, entry.coordDir
		s.mu.Unlock()
		again, err := s.setHelperFiles(entry.runID, sb.host, ref, dir)
		if err == nil {
			wait = helperFilesRetry
			continue
		}
		if !again || wait == helperFilesRetry {
			slog.Warn("scheduler: give a subsession beside its session its session directory", "run", entry.runID, "session", sb.host, "tried_again", again, "error", err)
		}
		if !again {
			continue
		}
		s.mu.Lock()
		sb.filesChanged = true
		s.mu.Unlock()
		select {
		case <-s.superCtx.Done():
		case <-time.After(wait):
		}
		wait = min(2*wait, helperFilesRetryMax)
	}
}

// setHelperFiles gives the guest of host's VM the files of dir, the
// session directory of the helper ref, as they are now. again reports a
// failure that a later try may not meet. A helper whose place is removed
// gets nothing; one that is ending takes them, as it may be placed again.
// Nor does one get them that the guest refuses the files for: its life
// is over, its guest is from before the call, or the files
// are more than a helper takes.
func (s *Scheduler) setHelperFiles(run, host domain.RunID, ref guest.HelperRef, dir string) (again bool, err error) {
	ctx, cancel := context.WithTimeout(s.superCtx, helperFilesLimit)
	defer cancel()
	slot, err := s.cfg.HelperSlots.GetHelperSlot(ctx, run)
	if errors.Is(err, store.ErrNotFound) || err == nil && (slot.State == store.HelperRemoved || slot.Incarnation != ref.Incarnation) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	// A read that fails sends nothing: the guest removes what a set lacks.
	files, err := helperFiles(dir)
	if err != nil {
		return true, err
	}
	g, err := s.cfg.Helpers.HelperGuest(ctx, host)
	if err != nil {
		return true, err
	}
	err = g.SetHelperFiles(ctx, ref, files)
	switch status.Code(err) {
	case codes.OK:
		return false, nil
	case codes.NotFound, codes.FailedPrecondition, codes.InvalidArgument, codes.Unimplemented:
		return false, err
	}
	return true, err
}
