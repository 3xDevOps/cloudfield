package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// maxExpiredStates bounds one hourly pass, whose removals share the disk
// with live sessions.
const maxExpiredStates = 200

const (
	stateExpiredNote  = "Removed this session's stored agent state: nobody had used the session since %s. Its chat and branch stay."
	resumesAnewNote   = " The agent kept its conversation there, so a resume starts a new one."
	resumesAShellNote = " The agent kept its conversation there, so a resume opens a login shell, and Start a new conversation starts the agent."
)

// The state of a session being expired moves to expiredPrefix and the
// session's id beside the state disks: the disk as expiredDisk, and an
// expiredState in expiredFile until the expiry is settled.
const (
	expiredPrefix = ".expired-"
	expiredDisk   = "state"
	expiredFile   = "expired.json"
)

// expiredState is what is left to do for a session once its state is gone.
type expiredState struct {
	At   time.Time `json:"at"`
	Note string    `json:"note"`
	// Conversation went with the state.
	Conversation string `json:"conversation,omitempty"`
}

type stateExpiry interface {
	UnusedRuns(ctx context.Context, before time.Time) ([]store.UnusedRun, error)
	ExpireRunState(ctx context.Context, run domain.RunID, before time.Time) (expired bool, err error)
	StatePoints(ctx context.Context, run domain.RunID) ([]artifact.Point, error)
}

func (s *Scheduler) expiredDir(run domain.RunID) string {
	return filepath.Join(s.vmDatabasesRoot(), expiredPrefix+string(run))
}

func noEntry(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	return false, err
}

func (s *Scheduler) goExpireStates() {
	s.goMove(func() {
		if err := s.expireStates(s.superCtx); err != nil && s.superCtx.Err() == nil {
			slog.Warn("scheduler: expire finished sessions' agent state", "error", err)
		}
	})
}

// expireStates finishes the expiries a crash or an error cut short, then
// expires the state of the sessions that are due.
func (s *Scheduler) expireStates(ctx context.Context) error {
	db, ok := s.cfg.Store.(stateExpiry)
	if !ok {
		return nil
	}
	entries, err := readRoot(s.vmDatabasesRoot())
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if run, cut := strings.CutPrefix(entry.Name(), expiredPrefix); cut {
			err = errors.Join(err, s.finishExpiry(ctx, domain.RunID(run)))
		}
	}
	if s.cfg.StateExpireAfter <= 0 {
		return err
	}
	before := s.cfg.Now().Add(-s.cfg.StateExpireAfter)
	runs, listErr := db.UnusedRuns(ctx, before)
	if listErr != nil {
		return errors.Join(err, listErr)
	}
	done := 0
	for _, r := range runs {
		if ctx.Err() != nil || done == maxExpiredStates {
			break
		}
		if none, _ := noEntry(s.vmStateDir(r.ID, false)); none && !r.Points {
			continue
		}
		expired, expireErr := s.expireState(ctx, db, r.ID, before)
		if expireErr != nil {
			err = errors.Join(err, fmt.Errorf("session %s: %w", r.ID, expireErr))
		}
		if expired {
			done++
		}
	}
	return err
}

// finishExpiry settles run's expiry, unless something holds the session,
// and removes what a settled one left, which no open session uses either.
func (s *Scheduler) finishExpiry(ctx context.Context, run domain.RunID) error {
	s.mu.Lock()
	settled, err := noEntry(filepath.Join(s.expiredDir(run), expiredFile))
	if err == nil && !settled && s.runs[run] == nil && s.pending[run] == nil {
		err = s.settleExpiredLocked(ctx, run)
		settled = err == nil
	}
	s.mu.Unlock()
	if !settled {
		return err
	}
	return os.RemoveAll(s.expiredDir(run))
}

// expireState drops both copies of run's agent state. It holds s.mu, under
// which a resume claims the row, from the check until the expiry is
// settled. What the expiry has to say is on disk before anything goes. The
// points go next, while the disk is whole and the session still records its
// conversation, so a failure there costs a resume nothing. From the move of
// the disk on, settleExpiredLocked finishes the expiry, before any resume.
func (s *Scheduler) expireState(ctx context.Context, db stateExpiry, run domain.RunID, before time.Time) (expired bool, err error) {
	s.mu.Lock()
	expired, err = s.expireStateLocked(ctx, db, run, before)
	s.mu.Unlock()
	if err != nil {
		return expired, err
	}
	return expired, os.RemoveAll(s.expiredDir(run))
}

func (s *Scheduler) expireStateLocked(ctx context.Context, db stateExpiry, run domain.RunID, before time.Time) (bool, error) {
	if s.runs[run] != nil || s.pending[run] != nil {
		return false, nil
	}
	// A record names a sandbox that recovery has yet to take up.
	if none, err := noEntry(s.sidecarPath(run)); err != nil || !none {
		return false, err
	}
	noDisk, err := noEntry(s.vmStateDir(run, false))
	if err != nil {
		return false, err
	}
	if noDisk {
		// Another pass can have expired it since the list.
		if points, pointsErr := db.StatePoints(ctx, run); pointsErr != nil || len(points) == 0 {
			return false, pointsErr
		}
	}
	if err = s.prepareExpiry(ctx, run, before); err != nil {
		return false, err
	}
	expired, err := db.ExpireRunState(ctx, run, before)
	if err == nil && expired && !noDisk {
		err = os.Rename(s.vmStateDir(run, false), filepath.Join(s.expiredDir(run), expiredDisk))
	}
	return expired, errors.Join(err, s.settleExpiredLocked(ctx, run))
}

func (s *Scheduler) prepareExpiry(ctx context.Context, run domain.RunID, before time.Time) error {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	state := expiredState{At: time.Now().UTC(), Note: fmt.Sprintf(stateExpiredNote, before.UTC().Format(time.DateOnly))}
	profile, _ := harness.Lookup(r.Harness)
	if s.sessionVMs() && len(profile.VMState) > 0 && len(profile.ConversationFiles) == 0 {
		state.Conversation = r.HarnessSessionID
		if r.Mode.Reopened() == domain.LaunchACP {
			state.Note += resumesAnewNote
		} else {
			state.Note += resumesAShellNote
		}
		if state.Conversation != "" {
			state.Note += " The earlier conversation was " + state.Conversation + "."
		}
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	dir := s.expiredDir(run)
	if err = errors.Join(os.RemoveAll(dir), os.MkdirAll(dir, 0o700)); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return writeFileAtomic(root, expiredFile, data)
}

// settleExpiredLocked notes the expiry of run's state, if that is gone, on
// the timeline and then clears the conversation that went with it. Running
// it again changes nothing. The caller holds s.mu, and nothing else holds
// the session.
func (s *Scheduler) settleExpiredLocked(ctx context.Context, run domain.RunID) error {
	file := filepath.Join(s.expiredDir(run), expiredFile)
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	went, err := s.stateWent(ctx, run)
	if err != nil {
		return err
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if errors.Is(err, store.ErrNotFound) {
		went = false
	} else if err != nil {
		return err
	}
	if went {
		var state expiredState
		if err = json.Unmarshal(data, &state); err != nil {
			return fmt.Errorf("scheduler: read %s: %w", file, err)
		}
		// The ID and time are the same on a retry, which the bus drops.
		if _, err = s.cfg.Bus.Publish(ctx, events.Event{
			ID: fmt.Sprintf("state-expired-%s-%d", run, state.At.UnixNano()), Time: state.At, WorkspaceID: r.WorkspaceID, RunID: run,
			Payload: events.TimelinePayload{Kind: events.TimelineNote, Message: state.Note, AgentNamed: true},
		}); err != nil {
			return fmt.Errorf("scheduler: note the expiry of the session's agent state: %w", err)
		}
		if state.Conversation != "" && r.HarnessSessionID == state.Conversation {
			if err = s.cfg.Store.SetRunAgentSession(ctx, run, ""); err != nil {
				return err
			}
		}
	}
	return os.Remove(file)
}

// stateWent reports whether the expiry prepared for run left it no state.
func (s *Scheduler) stateWent(ctx context.Context, run domain.RunID) (bool, error) {
	if moved, err := os.Lstat(filepath.Join(s.expiredDir(run), expiredDisk)); err == nil && moved.IsDir() {
		return true, nil
	}
	if none, err := noEntry(s.vmStateDir(run, false)); err != nil || !none {
		return false, err
	}
	db, ok := s.cfg.Store.(stateExpiry)
	if !ok {
		return false, nil
	}
	points, err := db.StatePoints(ctx, run)
	return len(points) == 0, err
}
