package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// savedPublisher is the git engine as a session whose machine is gone needs
// it (gitengine.Engine.PublishSaved).
type savedPublisher interface {
	PublishSaved(ctx context.Context, run *domain.Run, message string, author domain.GitIdentity, signingKey []byte) (gitengine.LastWork, error)
}

// machineLeaver is a WorkerSessions whose sessions can leave a machine a
// person removed.
type machineLeaver interface {
	// LeaveMachine makes run a session of this server. It is an error
	// unless the session's machine was removed, and asks that machine
	// nothing. Asked again it changes nothing.
	LeaveMachine(ctx context.Context, run domain.RunID) error
}

// BringFromLostMachine makes id, a session whose machine a person removed,
// an ended session of this server with what was last saved of it: its files
// and git work, and its agent's conversation. A resume then starts it here.
// With no save it has the commits this server has. What it has, and what is
// lost, is told in the session's timeline.
//
// It changes nothing while this server has no room for the session. Every
// step may be made again. The session leaves its machine before
// anything of it can start here, and one that was cut short after that is
// found as a session of this server with no sandbox.
func (s *Scheduler) BringFromLostMachine(ctx context.Context, id domain.RunID, actor domain.MemberID) error {
	leaver, leaves := s.cfg.WorkerSessions.(machineLeaver)
	if !leaves || s.saves == nil {
		return fmt.Errorf("%w: this server has no joined machines", ErrInvalidTransition)
	}
	r, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return err
	}
	if r.ChosenMachine == "" {
		return fmt.Errorf("%w: session %s is on the main server already", ErrInvalidTransition, id)
	}
	host, err := s.cfg.Store.GetHost(ctx, r.ChosenMachine)
	if err != nil {
		return err
	}
	if host.RemovedAt == nil && host.LostAt == nil {
		return fmt.Errorf("%w: machine %s was not removed, so session %s may still run there; remove the machine first", ErrInvalidTransition, host.Name, id)
	}
	// With no room for it here it stays where it is, to be asked again.
	room, err := s.reserve(ctx, &memoryClaim{bytes: startupMemoryBytes, op: opLaunch, run: id})
	if err != nil {
		return err
	}
	room()
	release, err := s.takeFromMachine(ctx, id)
	if err != nil {
		return err
	}
	defer release()

	message, author, key := s.commitIdentity(ctx, r, commitPrefix(domain.RunInterrupted)+taskLine(r.Task))
	publishCtx, cancel := context.WithTimeout(ctx, finalCommitTimeout+finalPublishTimeout)
	last, err := s.saves.PublishSaved(publishCtx, r, message, author, key)
	cancel()
	if err != nil {
		return err
	}
	if !last.At.IsZero() {
		s.recordFinal(ctx, id, finalResult{committed: last.Commit, published: last.Commit})
	}
	conversation, err := s.bringState(ctx, r, last.State)
	if err != nil {
		return err
	}
	if err = leaver.LeaveMachine(ctx, id); err != nil {
		return err
	}
	// The runtime has the session's VM as its machine's until it is told to
	// destroy it, which asks nothing of a machine that was removed.
	if sc, readErr := s.readSidecar(id); readErr == nil && sc.ContainerID != "" {
		if err = s.cfg.Runtime.Destroy(ctx, runtime.ID(sc.ContainerID)); err != nil && !errors.Is(err, runtime.ErrNotFound) {
			return err
		}
	}
	if err = s.endOnMachine(ctx, id, "machine "+host.Name+" was removed"); err != nil {
		return err
	}
	s.publishTimeline(ctx, r.WorkspaceID, id, actor, events.TimelineNote, movedHere(host.Name, last, conversation))
	return nil
}

// movedHere says what a session has left once it is the main server's.
func movedHere(machine string, last gitengine.LastWork, conversation bool) string {
	var text string
	if last.At.IsZero() {
		text = fmt.Sprintf("This session is now on the main server. No files were saved from %s, so it has the last commit the main server has (%s).", machine, last.Commit[:min(len(last.Commit), 10)])
	} else {
		text = fmt.Sprintf("This session is now on the main server, with its last save on %s, made %s. Later changes to its files are lost, and so is what was running.",
			machine, last.At.UTC().Format("2006-01-02 15:04 UTC"))
		if n := len(last.LeftOut); n > 0 {
			told := make([]string, 0, maxLeftOutTold)
			for _, work := range last.LeftOut[:min(n, maxLeftOutTold)] {
				// What follows is how to keep it in a session that has it.
				what, _, _ := strings.Cut(work, ": ")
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

// takeFromMachine lets go of the owner of a session whose machine is gone,
// without a call to that machine, and keeps every other start of it out
// until release.
func (s *Scheduler) takeFromMachine(ctx context.Context, id domain.RunID) (release func(), err error) {
	s.mu.Lock()
	entry := s.runs[id]
	if s.pending[id] != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("%w: session %s is still starting; try again", ErrInvalidTransition, id)
	}
	if s.leaving[id] {
		s.mu.Unlock()
		return nil, fmt.Errorf("%w: session %s is already being started elsewhere", ErrInvalidTransition, id)
	}
	if s.leaving == nil {
		s.leaving = map[domain.RunID]bool{}
	}
	s.leaving[id] = true
	s.mu.Unlock()
	release = func() {
		s.mu.Lock()
		delete(s.leaving, id)
		s.mu.Unlock()
	}
	if entry == nil {
		return release, nil
	}
	if err = entry.lockLifecycle(ctx); err != nil {
		release()
		return nil, err
	}
	s.letGoOfRecovery(entry)
	entry.lifecycleMu.Unlock()
	return release, nil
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

// bringState puts the saved state disk of r, whose machine is gone, where a
// sandbox of this server takes it from, and reports whether there was one:
// the disk of the point saved, no other where that is lost, and the newest
// one where the checkout names none. The list of its directories is this server's own already: it
// numbered them for the machine.
func (s *Scheduler) bringState(ctx context.Context, r *domain.Run, saved artifact.Digest) (bool, error) {
	if s.cfg.StateObjects == nil {
		return false, nil
	}
	dir := s.vmStateDir(r.ID, false)
	disk := filepath.Join(dir, "disk.img")
	if _, err := os.Lstat(disk); err == nil {
		return true, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	// An agent with no data of its own has no list, and needs no disk.
	dirs, err := readStateDirs(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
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
	if saved != (artifact.Digest{}) {
		points = slices.DeleteFunc(points, func(p artifact.Point) bool { return p.Manifest != saved })
	}
	scratch, err := os.MkdirTemp(s.vmDatabasesRoot(), ".bring-")
	if err != nil {
		return false, fmt.Errorf("scheduler: bring the session's state disk here: %w", err)
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	for _, p := range points {
		from := filepath.Join(scratch, "state")
		if err = s.cfg.StateObjects.RestoreState(ctx, p, from); err != nil {
			slog.Warn("scheduler: a saved state disk does not read back", "run", r.ID, "saved", p.At, "error", err)
			continue
		}
		// The list goes first: a disk is there only once it can be read.
		if err = writeStateDirs(dir, dirs); err == nil {
			err = os.Rename(filepath.Join(from, "disk.img"), disk)
		}
		if err != nil {
			return false, fmt.Errorf("scheduler: bring the session's state disk here: %w", err)
		}
		return true, nil
	}
	return false, nil
}
