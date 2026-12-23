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
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// A session whose joined machine a person removed goes on as a session of
// this server in one recorded move (store.RunTransfer). What it goes on
// from is chosen once, and recorded with the change of its placement. It
// then leaves the machine, as an ended session, and what was saved is put in
// place as the first step of its next sandbox's build. Each step is made
// again from the record after a failure or a restart.

// savedPublisher is the git engine as such a session needs it.
type savedPublisher interface {
	LastSaved(run *domain.Run) (gitengine.SavedWork, error)
	PublishSaved(ctx context.Context, run *domain.Run, digest, message string, author domain.GitIdentity, signingKey []byte) (gitengine.PublishedSave, error)
}

// transferStore records the moves. *store.DB is one on a server that can
// have joined machines.
type transferStore interface {
	BeginRunTransfer(ctx context.Context, t store.RunTransfer, keepPark bool, now time.Time) error
	RunTransfer(ctx context.Context, run domain.RunID) (store.RunTransfer, error)
	RunTransfersLeaving(ctx context.Context) (map[domain.RunID]bool, error)
	SetRunTransferStage(ctx context.Context, run domain.RunID, from, to string, now time.Time) error
	KeepOnlyStatePoint(ctx context.Context, run domain.RunID, manifest artifact.Digest) error
}

// machineLeaver is a WorkerSessions whose sessions can leave a machine a
// person removed.
type machineLeaver interface {
	// StoppedOnMachine is nil once machine was removed and the sandbox run
	// had there at generation cannot run any more. It asks the machine
	// nothing.
	StoppedOnMachine(ctx context.Context, run domain.RunID, generation int64, machine domain.HostID) error
	// LeftMachine takes down what this server kept for that sandbox. Asked
	// again it changes nothing.
	LeftMachine(ctx context.Context, run domain.RunID, generation int64, machine domain.HostID) error
}

// movedWork is what a session goes on from. Save is empty for none, and
// Park says that it goes on from its parked checkout. Database is whether
// its agent keeps its conversation on a state disk, State the point of the
// one that goes with the files, and Conversation the conversation in it.
type movedWork struct {
	Machine      string          `json:"machine"`
	Save         string          `json:"save,omitempty"`
	Park         bool            `json:"park,omitempty"`
	At           time.Time       `json:"at,omitzero"`
	LeftOut      []string        `json:"left_out,omitempty"`
	Database     bool            `json:"database,omitempty"`
	State        artifact.Digest `json:"state,omitzero"`
	Conversation string          `json:"conversation,omitempty"`
}

// comesHere reports whether r is still to leave a machine that was removed
// before it can start. asked is a person who asks for that: a session that
// is neither on such a machine nor came from one is then refused.
func (s *Scheduler) comesHere(ctx context.Context, r *domain.Run, asked bool) (bool, error) {
	if s.moves == nil {
		if asked {
			return false, fmt.Errorf("%w: this server has no joined machines", ErrInvalidTransition)
		}
		return false, nil
	}
	t, err := s.moves.RunTransfer(ctx, r.ID)
	switch {
	case err == nil:
		return t.Stage == store.TransferLeaving, nil
	case !errors.Is(err, store.ErrNotFound):
		return false, err
	case asked && r.ChosenMachine == "":
		return false, fmt.Errorf("%w: session %s is on the main server already", ErrInvalidTransition, r.ID)
	}
	return asked, nil
}

// moveHere makes id, a session whose machine a person removed, an ended
// session of this server, and ends a move that was cut short. It changes
// nothing for one that has left its machine.
func (s *Scheduler) moveHere(ctx context.Context, id domain.RunID, actor domain.MemberID) error {
	release, err := s.takeFromMachine(ctx, id)
	if err != nil || release == nil {
		return err
	}
	defer release()
	ctx, letGo, err := s.holdRun(ctx, id)
	if err != nil {
		return err
	}
	defer letGo()
	r, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return err
	}
	t, err := s.moves.RunTransfer(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		if t, err = s.beginMove(ctx, r, actor); err == nil {
			r, err = s.cfg.Store.GetRun(ctx, id)
		}
	}
	if err != nil || t.Stage != store.TransferLeaving {
		return err
	}
	return s.leaveMachine(ctx, r, t)
}

// leavable is the machine r is to leave, and an error unless a person
// removed it and its sandbox of r cannot run any more.
func (s *Scheduler) leavable(ctx context.Context, r *domain.Run) (*domain.Host, error) {
	host, err := s.cfg.Store.GetHost(ctx, r.ChosenMachine)
	if err != nil {
		return nil, err
	}
	if host.RemovedAt == nil && host.LostAt == nil {
		return nil, fmt.Errorf("%w: machine %s was not removed, so session %s may still run there; remove the machine first", ErrInvalidTransition, host.Name, r.ID)
	}
	return host, s.cfg.WorkerSessions.(machineLeaver).StoppedOnMachine(ctx, r.ID, r.VMGeneration, host.ID)
}

// beginMove chooses what r goes on from and records it with the change of
// its placement, once nothing on its machine can run r any more.
func (s *Scheduler) beginMove(ctx context.Context, r *domain.Run, actor domain.MemberID) (store.RunTransfer, error) {
	none := store.RunTransfer{}
	host, err := s.leavable(ctx, r)
	if err != nil {
		return none, err
	}
	work := movedWork{Machine: host.Name}
	saved, err := s.saves.LastSaved(r)
	if err != nil {
		return none, err
	}
	parks, err := s.selectedParks(ctx, r.ID)
	if err != nil {
		return none, err
	}
	if _, err = readStateDirs(s.vmStateDir(r.ID, false)); err == nil {
		work.Database = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return none, err
	}
	// The checkout image of a sandbox that was stopped whole, where no later
	// sandbox was saved: its state disk is that of the same stop.
	if park, ok := parks[r.ID]; ok && park.Readable && (saved.Digest == "" || park.Generation >= saved.Generation) {
		work.Park, work.At, work.Conversation = true, park.At, r.HarnessSessionID
		points, pointsErr := s.cfg.StatePoints.StatePoints(ctx, r.ID)
		if pointsErr != nil {
			return none, pointsErr
		}
		for _, p := range points {
			if p.Capture == park.Capture {
				work.State = p.Manifest
			}
		}
	} else if saved.Digest != "" {
		work.Save, work.At, work.LeftOut, work.State, work.Conversation = saved.Digest, saved.At, saved.LeftOut, saved.State, saved.Conversation
	}
	raw, err := json.Marshal(work)
	if err != nil {
		return none, err
	}
	t := store.RunTransfer{Run: r.ID, Machine: host.ID, Generation: r.VMGeneration, Work: raw, Actor: actor, Stage: store.TransferLeaving}
	return t, s.moves.BeginRunTransfer(ctx, t, work.Park, time.Now())
}

// leaveMachine ends what r, by its rows this server's already, had on the
// machine t names.
func (s *Scheduler) leaveMachine(ctx context.Context, r *domain.Run, t store.RunTransfer) error {
	var work movedWork
	if err := json.Unmarshal(t.Work, &work); err != nil {
		return fmt.Errorf("scheduler: read the move of session %s: %w", r.ID, err)
	}
	if err := s.cfg.WorkerSessions.(machineLeaver).LeftMachine(ctx, r.ID, t.Generation, t.Machine); err != nil {
		return err
	}
	// The runtime has the session's VM as its machine's until it is told to
	// destroy it, which asks nothing of a machine that was removed.
	if sc, err := s.readSidecar(r.ID); err == nil && sc.ContainerID != "" {
		if err = s.cfg.Runtime.Destroy(ctx, runtime.ID(sc.ContainerID)); err != nil && !errors.Is(err, runtime.ErrNotFound) {
			return err
		}
	}
	if err := s.endOnMachine(ctx, r.ID, "machine "+work.Machine+" was removed"); err != nil {
		return err
	}
	return s.moves.SetRunTransferStage(ctx, r.ID, store.TransferLeaving, store.TransferRestoring, time.Now())
}

// restoreMoved puts the saved work of run, which left a machine, where its
// next sandbox takes it from: its files as a commit on its branch, its git
// work and its agent's state disk. It changes run's conversation to the one
// on that disk, and tells in the timeline what the session has. The caller
// keeps every start of the session out.
func (s *Scheduler) restoreMoved(ctx context.Context, run *domain.Run) error {
	if s.moves == nil {
		return nil
	}
	t, err := s.moves.RunTransfer(ctx, run.ID)
	if errors.Is(err, store.ErrNotFound) || err == nil && t.Stage == store.TransferDone {
		return nil
	}
	if err != nil {
		return err
	}
	var work movedWork
	if err = json.Unmarshal(t.Work, &work); err != nil {
		return fmt.Errorf("scheduler: read the move of session %s: %w", run.ID, err)
	}
	message, author, key := s.commitIdentity(ctx, run, commitPrefix(domain.RunInterrupted)+taskLine(run.Task))
	published, err := s.saves.PublishSaved(ctx, run, work.Save, message, author, key)
	if err != nil {
		return err
	}
	if work.Save != "" {
		final := finalResult{committed: published.Commit}
		if published.Beside == "" {
			final.published = published.Commit
		}
		s.recordFinal(ctx, run.ID, final)
	}
	kept := true
	if work.Database {
		if kept, err = s.bringState(ctx, run, work.State); err != nil {
			return err
		}
		conversation := work.Conversation
		if !kept {
			conversation = ""
		}
		if conversation != run.HarnessSessionID {
			if err = s.cfg.Store.SetRunAgentSession(ctx, run.ID, conversation); err != nil {
				return err
			}
			run.HarnessSessionID = conversation
		}
		kept = conversation != ""
	}
	s.publishTimeline(ctx, run.WorkspaceID, run.ID, t.Actor, events.TimelineNote, movedHere(work, published, kept))
	return s.moves.SetRunTransferStage(ctx, run.ID, store.TransferRestoring, store.TransferDone, time.Now())
}

// movedHere says what a session has left once it is the main server's.
func movedHere(work movedWork, published gitengine.PublishedSave, conversation bool) string {
	var text string
	if work.At.IsZero() {
		text = fmt.Sprintf("This session is now on the main server. No files were saved from %s, so it has the last commit the main server has (%s).", work.Machine, published.Commit[:min(len(published.Commit), 10)])
	} else {
		text = fmt.Sprintf("This session is now on the main server, with its last save on %s, made %s. Later changes to its files are lost, and so is what was running.",
			work.Machine, work.At.UTC().Format("2006-01-02 15:04 UTC"))
		if published.Beside != "" {
			text += fmt.Sprintf(" Its branch has other commits by now, so its checkout is at those, and the saved files are the commit %s there.", published.Beside)
		}
		if n := len(work.LeftOut); n > 0 {
			told := make([]string, 0, maxLeftOutTold)
			for _, left := range work.LeftOut[:min(n, maxLeftOutTold)] {
				// What follows is how to keep it in a session that has it.
				what, _, _ := strings.Cut(left, ": ")
				told = append(told, what)
			}
			text += " That save left out: " + strings.Join(told, "; ")
			if n > maxLeftOutTold {
				text += fmt.Sprintf(" and %d more", n-maxLeftOutTold)
			}
			text += "."
		}
	}
	if !conversation {
		text += " Its conversation was not saved, so it starts a new one."
	}
	return text
}

// takeFromMachine lets go of the owner of a session that is still to leave
// its machine, without a call to that machine, and keeps every start, stop
// and end of it out until release. release is nil for a session that has
// left: whatever owns that is not touched. Neither is the owner of one that
// may not leave.
func (s *Scheduler) takeFromMachine(ctx context.Context, id domain.RunID) (release func(), err error) {
	for {
		r, readErr := s.cfg.Store.GetRun(ctx, id)
		if readErr != nil {
			return nil, readErr
		}
		if r.ChosenMachine != "" {
			if _, err = s.leavable(ctx, r); err != nil {
				return nil, err
			}
		}
		s.mu.Lock()
		entry := s.runs[id]
		switch {
		case s.pending[id] != nil:
			err = fmt.Errorf("%w: session %s is still starting; try again", ErrInvalidTransition, id)
		case entry != nil && entry.moving:
			err = fmt.Errorf("%w: session %s is being moved to another login; try again", ErrInvalidTransition, id)
		}
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
		unlock := func() {}
		if entry != nil {
			if err = entry.lockLifecycle(ctx); err != nil {
				return nil, err
			}
			unlock = entry.lifecycleMu.Unlock
		}
		// Another move may have ended while this one waited.
		if r, err = s.cfg.Store.GetRun(ctx, id); err != nil {
			unlock()
			return nil, err
		}
		if r.ChosenMachine == "" {
			t, transferErr := s.moves.RunTransfer(ctx, id)
			if transferErr != nil || t.Stage != store.TransferLeaving {
				unlock()
				return nil, transferErr
			}
		}
		// Its record lasts as long as the move, and anything else that asks
		// for the session finds one that is ending.
		mine := &supervised{runID: id, workspaceID: r.WorkspaceID, status: domain.RunInterrupted, gone: true, done: make(chan struct{})}
		mine.lifecycleMu.Lock()
		s.mu.Lock()
		if s.runs[id] != entry || s.pending[id] != nil || entry != nil && entry.moving {
			s.mu.Unlock()
			unlock()
			continue
		}
		if entry != nil {
			s.closeDone(entry)
		}
		s.runs[id] = mine
		s.syncRunUserReservationsLocked()
		s.mu.Unlock()
		unlock()
		return func() {
			s.mu.Lock()
			if s.runs[id] == mine {
				delete(s.runs, id)
			}
			s.mu.Unlock()
			s.closeDone(mine)
			mine.lifecycleMu.Unlock()
		}, nil
	}
}

// endOnRemovedMachine ends an open session whose machine a person removed:
// it leaves the machine, and its saved files are put on its branch after
// that. It reports false for any other session.
func (s *Scheduler) endOnRemovedMachine(ctx context.Context, id domain.RunID, actor domain.MemberID, allowed func() error) (bool, error) {
	if s.moves == nil {
		return false, nil
	}
	r, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil || r.ChosenMachine == "" || r.Status.Terminal() {
		return false, err
	}
	if host, hostErr := s.cfg.Store.GetHost(ctx, r.ChosenMachine); hostErr != nil || host.RemovedAt == nil && host.LostAt == nil {
		return false, hostErr
	}
	if allowed != nil {
		if err = allowed(); err != nil {
			return true, err
		}
	}
	if err = s.moveHere(ctx, id, actor); err != nil {
		return true, err
	}
	s.goMove(func() {
		held, release, holdErr := s.holdKept(s.superCtx, id)
		if holdErr != nil {
			// It is being resumed, which restores it.
			return
		}
		defer release()
		restoreCtx, cancel := context.WithTimeout(s.superCtx, finalCommitTimeout+finalPublishTimeout)
		defer cancel()
		if restoreErr := s.restoreMoved(restoreCtx, held); restoreErr != nil {
			slog.Warn("scheduler: the saved work of a session that left a removed machine is not on its branch yet; its resume tries again", "run", id, "error", restoreErr)
		}
	})
	return true, nil
}

// finishLeaving ends the moves in leaving that an earlier server began.
func (s *Scheduler) finishLeaving(leaving map[domain.RunID]bool) {
	for id := range leaving {
		s.goMove(func() {
			if err := s.moveHere(s.superCtx, id, ""); err != nil {
				slog.Warn("scheduler: a session has not left its removed machine yet; its resume tries again", "run", id, "error", err)
			}
		})
	}
}

// endOnMachine records that the session ended with its machine, unless it
// had ended before.
func (s *Scheduler) endOnMachine(ctx context.Context, id domain.RunID, reason string) error {
	s.mu.Lock()
	fresh, err := s.cfg.Store.GetRun(ctx, id)
	if err == nil && !fresh.Status.Terminal() {
		err = s.transitionLocked(ctx, id, fresh.WorkspaceID, fresh.Status, domain.RunInterrupted, reason, "")
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if err = s.MarkDevelopmentContainerEnded(ctx, id); err != nil {
		return err
	}
	if err = s.StopDevelopmentRun(ctx, id); err != nil {
		return err
	}
	s.removeSidecar(id)
	return nil
}

const (
	// maxLeftOutTold bounds what the timeline names of the work a save did
	// not hold.
	maxLeftOutTold = 5
	// machineStateDir is the one directory a joined machine keeps on a
	// session's state disk, which holds the numbered ones.
	machineStateDir = "0"
	// machineStatePrefix marks a directory of a state disk's list as one
	// inside machineStateDir. It is in the list, which every saved state
	// disk carries, so the disk is read right wherever it is restored.
	machineStatePrefix = "0:"
)

// bringState puts the state disk of the point saved, that of r on a machine
// that is gone, where a sandbox of this server takes it from, and reports
// whether there is one. With none, and with one that is lost for good, r
// starts with an empty state, and no other disk of it is taken in its
// place. The list of its directories is this server's own already: it
// numbered them for the machine.
func (s *Scheduler) bringState(ctx context.Context, r *domain.Run, saved artifact.Digest) (bool, error) {
	dir := s.vmStateDir(r.ID, false)
	fresh := func() error {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("scheduler: start the session with an empty state disk: %w", err)
		}
		return s.moves.KeepOnlyStatePoint(ctx, r.ID, artifact.Digest{})
	}
	if s.cfg.StateObjects == nil || saved == (artifact.Digest{}) {
		return false, fresh()
	}
	disk := filepath.Join(dir, "disk.img")
	if _, err := os.Lstat(disk); err == nil {
		return true, s.moves.KeepOnlyStatePoint(ctx, r.ID, saved)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	dirs, err := readStateDirs(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, fresh()
	}
	if err != nil {
		return false, err
	}
	for i, d := range dirs {
		if !strings.HasPrefix(d, machineStatePrefix) {
			dirs[i] = machineStatePrefix + d
		}
	}
	defer s.cfg.StateObjects.Hold()()
	points, err := s.cfg.StatePoints.StatePoints(ctx, r.ID)
	if err != nil {
		return false, err
	}
	at := slices.IndexFunc(points, func(p artifact.Point) bool { return p.Manifest == saved })
	if at < 0 {
		return false, fresh()
	}
	scratch, err := os.MkdirTemp(s.vmDatabasesRoot(), ".bring-")
	if err != nil {
		return false, fmt.Errorf("scheduler: bring the session's state disk here: %w", err)
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	from := filepath.Join(scratch, "state")
	err = s.cfg.StateObjects.RestoreState(ctx, points[at], from)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, artifact.ErrCorrupt) {
		slog.Warn("scheduler: a saved state disk is lost", "run", r.ID, "saved", points[at].At, "error", err)
		return false, fresh()
	}
	// The list goes first: a disk is there only once it can be read.
	if err == nil {
		err = writeStateDirs(dir, dirs)
	}
	if err == nil {
		err = os.Rename(filepath.Join(from, "disk.img"), disk)
	}
	if err != nil {
		return false, fmt.Errorf("scheduler: bring the session's state disk here: %w", err)
	}
	return true, s.moves.KeepOnlyStatePoint(ctx, r.ID, saved)
}
