package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// maxExpiredStates bounds one hourly pass, whose removals share the disk
// with live sessions.
const maxExpiredStates = 200

const (
	stateExpiredNote        = "Removed this session's stored agent state: nobody had used the session since %s. Its chat and branch stay."
	conversationExpiredNote = " The agent kept its conversation there, so after a resume it starts a new one."
)

type stateExpiry interface {
	UnusedRuns(ctx context.Context, before time.Time) ([]store.UnusedRun, error)
	ExpireRunState(ctx context.Context, run domain.RunID, before time.Time, forget bool) (conversation string, expired bool, err error)
}

func (s *Scheduler) goExpireStates() {
	s.goMove(func() {
		if err := s.expireStates(s.superCtx); err != nil && s.superCtx.Err() == nil {
			slog.Warn("scheduler: expire finished sessions' agent state", "error", err)
		}
	})
}

func (s *Scheduler) expireStates(ctx context.Context) error {
	db, ok := s.cfg.Store.(stateExpiry)
	if !ok || s.cfg.StateExpireAfter <= 0 {
		return nil
	}
	before := s.cfg.Now().Add(-s.cfg.StateExpireAfter)
	runs, err := db.UnusedRuns(ctx, before)
	if err != nil {
		return err
	}
	done := 0
	for _, r := range runs {
		if ctx.Err() != nil || done == maxExpiredStates {
			break
		}
		if _, statErr := os.Lstat(s.vmStateDir(r.ID, false)); !r.Points && errors.Is(statErr, fs.ErrNotExist) {
			continue
		}
		expired, expireErr := s.expireState(ctx, db, r, before)
		if expireErr != nil {
			err = errors.Join(err, expireErr)
		}
		if expired {
			done++
		}
	}
	return err
}

// expireState drops both copies of r's agent state. It holds s.mu, under
// which a resume claims the row, from the check to the move of the disk, so
// a resume finds all of the state or none. The points go first: a crash
// before the move leaves a whole disk to the next pass, and one after it an
// orphan to the scratch sweep.
func (s *Scheduler) expireState(ctx context.Context, db stateExpiry, r store.UnusedRun, before time.Time) (bool, error) {
	profile, _ := harness.Lookup(r.Harness)
	onDisk := s.sessionVMs() && len(profile.VMState) > 0 && len(profile.ConversationFiles) == 0
	conversation, aside, expired, err := s.dropState(ctx, db, r.ID, before, onDisk)
	if expired && err == nil {
		note := fmt.Sprintf(stateExpiredNote, before.UTC().Format(time.DateOnly))
		if onDisk {
			note += conversationExpiredNote
			if conversation != "" {
				note += " The earlier one was " + conversation + "."
			}
		}
		s.publishAgentNote(ctx, r.WorkspaceID, r.ID, "", note)
	}
	if aside != "" {
		err = errors.Join(err, os.RemoveAll(aside))
	}
	if err != nil {
		return expired, fmt.Errorf("session %s: %w", r.ID, err)
	}
	return expired, nil
}

func (s *Scheduler) dropState(ctx context.Context, db stateExpiry, run domain.RunID, before time.Time, forget bool) (conversation, aside string, expired bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[run] != nil || s.pending[run] != nil {
		return "", "", false, nil
	}
	// A record names a sandbox that recovery has yet to take up.
	if _, err = os.Lstat(s.sidecarPath(run)); !errors.Is(err, fs.ErrNotExist) {
		return "", "", false, err
	}
	if conversation, expired, err = db.ExpireRunState(ctx, run, before, forget); err != nil || !expired {
		return "", "", false, err
	}
	dir := s.vmStateDir(run, false)
	if _, err = os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return conversation, "", true, nil
	}
	if aside, err = os.MkdirTemp(s.vmDatabasesRoot(), ".expired-"); err == nil {
		err = os.Rename(dir, filepath.Join(aside, "state"))
	}
	return conversation, aside, true, err
}
