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

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
	UnpublishedRunTransfers(ctx context.Context) (map[domain.RunID]string, error)
	SetRunTransferStage(ctx context.Context, run domain.RunID, from, to string, work json.RawMessage, now time.Time) error
	ParkConversation(ctx context.Context, run domain.RunID, manifest artifact.Digest) (conversation string, known bool, err error)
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
	Beside       string          `json:"beside,omitempty"`
	Park         bool            `json:"park,omitempty"`
	At           time.Time       `json:"at,omitzero"`
	LeftOut      []string        `json:"left_out,omitempty"`
	Database     bool            `json:"database,omitempty"`
	State        artifact.Digest `json:"state,omitzero"`
	Conversation string          `json:"conversation,omitempty"`
}

// canMove reports whether this server can bring a session here. A move that
// began stays on record on one that cannot, as after its recovery settings
// were turned off, and is refused with moveOff.
func (s *Scheduler) canMove() bool {
	_, leaves := s.cfg.WorkerSessions.(machineLeaver)
	return leaves && s.saves != nil && s.cfg.StateObjects != nil
}

func moveOff(run domain.RunID) error {
	return fmt.Errorf("%w: the saved work of session %s is not in place yet, and this server cannot put it there now; turn on durable-commits, carry-git-work and the VM session runtime again", ErrInvalidTransition, run)
}

// comesHere reports whether r is still to leave a machine that was removed
// before it can start. asked is a person who asks for that: a session that
// is neither on such a machine nor came from one is then refused.
func (s *Scheduler) comesHere(ctx context.Context, r *domain.Run, asked bool) (bool, error) {
	none := fmt.Errorf("%w: this server has no joined machines", ErrInvalidTransition)
	if s.moves == nil {
		if asked {
			return false, none
		}
		return false, nil
	}
	t, err := s.moves.RunTransfer(ctx, r.ID)
	switch {
	case err == nil:
		return t.Stage == store.TransferLeaving, nil
	case !errors.Is(err, store.ErrNotFound):
		return false, err
	case asked && !s.canMove():
		return false, none
	case asked && r.ChosenMachine == "":
		return false, fmt.Errorf("%w: session %s is on the main machine already", ErrInvalidTransition, r.ID)
	}
	return asked, nil
}

// moveHere makes id, a session whose machine a person removed, an ended
// session of this server, and ends a move that was cut short. It changes
// nothing for one that has left its machine. as is how a person who ends it
// has it end, and nil where nobody does: it then ended with its machine.
func (s *Scheduler) moveHere(ctx context.Context, id domain.RunID, actor domain.MemberID, as *endIntent) (err error) {
	if !s.canMove() {
		return moveOff(id)
	}
	release, err := s.takeFromMachine(ctx, id)
	if err != nil || release == nil {
		return err
	}
	defer func() { release(err == nil) }()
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
	return s.leaveMachine(ctx, r, t, as)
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
		work.Park, work.At = true, park.At
		// One that is not known is none: another could be of a later disk.
		if work.Conversation, _, err = s.moves.ParkConversation(ctx, r.ID, park.Manifest); err != nil {
			return none, err
		}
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
func (s *Scheduler) leaveMachine(ctx context.Context, r *domain.Run, t store.RunTransfer, as *endIntent) error {
	var work movedWork
	if err := json.Unmarshal(t.Work, &work); err != nil {
		return fmt.Errorf("scheduler: read the move of session %s: %w", r.ID, err)
	}
	if err := s.cfg.WorkerSessions.(machineLeaver).LeftMachine(ctx, r.ID, t.Generation, t.Machine); err != nil {
		return err
	}
	// The runtime has the session's VM as its machine's until it is told to
	// destroy it, which asks nothing of a machine that was removed.
	sc, err := s.readSidecar(r.ID)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if sc.Ending != nil && sc.Ending.Kind == endKindEnding {
		as = sc.Ending
	}
	if sc.ContainerID != "" {
		if err = s.cfg.Runtime.Destroy(ctx, runtime.ID(sc.ContainerID)); err != nil && !errors.Is(err, runtime.ErrNotFound) {
			return err
		}
	}
	if err := s.endOnMachine(ctx, r.ID, "machine "+work.Machine+" was removed", as); err != nil {
		return err
	}
	return s.moves.SetRunTransferStage(ctx, r.ID, store.TransferLeaving, store.TransferPublishing, t.Work, time.Now())
}

// movedFrom is run's move and what it goes on from, and false where it made
// none, or one that is over.
func (s *Scheduler) movedFrom(ctx context.Context, run domain.RunID) (t store.RunTransfer, work movedWork, open bool, err error) {
	if s.moves == nil {
		return t, work, false, nil
	}
	t, err = s.moves.RunTransfer(ctx, run)
	if errors.Is(err, store.ErrNotFound) {
		return t, work, false, nil
	}
	if err == nil {
		if err = json.Unmarshal(t.Work, &work); err != nil {
			err = fmt.Errorf("scheduler: read the move of session %s: %w", run, err)
		}
	}
	return t, work, err == nil && t.Stage != store.TransferDone, err
}

// publishMoved puts the saved files of run, which left a machine, on its
// branch, with its git work for its next checkout, and tells in the timeline
// what the session has. The caller keeps every start of the session out.
func (s *Scheduler) publishMoved(ctx context.Context, run *domain.Run) error {
	t, work, open, err := s.movedFrom(ctx, run.ID)
	if err != nil || !open || t.Stage != store.TransferPublishing {
		return err
	}
	if !s.canMove() {
		return moveOff(run.ID)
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
		} else {
			// The branch moved. Keep the private ref with the transfer so
			// a later delete still warns before removing its only copy.
			work.Beside = published.Beside
			if t.Work, err = json.Marshal(work); err != nil {
				return err
			}
		}
		s.recordFinal(ctx, run.ID, final)
	}
	s.publishTimeline(ctx, run.WorkspaceID, run.ID, t.Actor, events.TimelineNote, movedHere(work, published))
	return s.moves.SetRunTransferStage(ctx, run.ID, store.TransferPublishing, store.TransferRestoring, t.Work, time.Now())
}

// restoreMoved puts all the saved work of run, which left a machine, where
// its next sandbox takes it from: what publishMoved does, and its agent's
// state disk. It changes run's conversation to the one on that disk, and has
// settle record that before the move is over, also where an earlier try had
// changed it. The caller keeps every other start of the session out.
func (s *Scheduler) restoreMoved(ctx context.Context, run *domain.Run, settle func() error) error {
	if err := s.publishMoved(ctx, run); err != nil {
		return err
	}
	t, work, open, err := s.movedFrom(ctx, run.ID)
	if err != nil || !open {
		return err
	}
	if !s.canMove() {
		return moveOff(run.ID)
	}
	if work.Database {
		kept, bringErr := s.bringState(ctx, run, work.State)
		if bringErr != nil {
			return bringErr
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
		if err = settle(); err != nil {
			return err
		}
		if conversation == "" {
			s.publishTimeline(ctx, run.WorkspaceID, run.ID, t.Actor, events.TimelineNote, "This session's conversation was not saved, so it starts a new one.")
		}
	}
	return s.moves.SetRunTransferStage(ctx, run.ID, store.TransferRestoring, store.TransferDone, t.Work, time.Now())
}

// movedHere says what a session has left once it is the main server's.
func movedHere(work movedWork, published gitengine.PublishedSave) string {
	var text string
	if work.At.IsZero() {
		text = fmt.Sprintf("This session is now on the main machine. No files were saved from %s, so it has the last commit the main machine has (%s).", work.Machine, published.Commit[:min(len(published.Commit), 10)])
	} else {
		text = fmt.Sprintf("This session is now on the main machine, with its last save on %s, made %s. Later changes to its files are lost, and so is what was running.",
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
	return text
}

// takeFromMachine lets go of the owner of a session that is still to leave
// its machine, without a call to that machine, and keeps every start, stop
// and end of it out until release. release is nil for a session that has
// left: whatever owns that is not touched. Neither is the owner of one that
// may not leave.
func (s *Scheduler) takeFromMachine(ctx context.Context, id domain.RunID) (release func(left bool), err error) {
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
		// A recorded end owns its retries. Keep it until the move succeeds
		// so a failed step can still set its retry time and be drained.
		ending := entry != nil && entry.end != nil
		if !ending {
			s.closeDone(entry)
		}
		s.runs[id] = mine
		s.syncRunUserReservationsLocked()
		s.mu.Unlock()
		unlock()
		return func(left bool) {
			s.mu.Lock()
			if s.runs[id] == mine {
				if ending && !left {
					s.runs[id] = entry
					s.syncRunUserReservationsLocked()
				} else {
					delete(s.runs, id)
					if ending {
						s.closeDone(entry)
					}
				}
			}
			s.mu.Unlock()
			s.closeDone(mine)
			mine.lifecycleMu.Unlock()
		}, nil
	}
}

// onRemovedMachine reports whether r is on a machine a person removed, or was
// leaving one as the server stopped.
func (s *Scheduler) onRemovedMachine(ctx context.Context, r *domain.Run) (bool, error) {
	if s.moves == nil {
		return false, nil
	}
	if r.ChosenMachine != "" && !s.canMove() {
		return false, nil
	}
	if r.ChosenMachine == "" {
		t, _, open, err := s.movedFrom(ctx, r.ID)
		return open && t.Stage == store.TransferLeaving, err
	}
	host, err := s.cfg.Store.GetHost(ctx, r.ChosenMachine)
	return err == nil && (host.RemovedAt != nil || host.LostAt != nil), err
}

// saveFromRemovedMachine is what whatever ends or deletes session id does
// first: one on a removed machine leaves it, as an ended session of this
// server, and the files of its last save are put on its branch. unpublished
// is why they could not be, which the timeline then says too. It is nothing
// for any other session, and for one a build has, which does the same. as is
// moveHere's.
func (s *Scheduler) saveFromRemovedMachine(ctx context.Context, id domain.RunID, actor domain.MemberID, as *endIntent) (unpublished, err error) {
	if s.moves == nil {
		return nil, nil
	}
	r, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, err
	}
	removed, err := s.onRemovedMachine(ctx, r)
	if err == nil && removed {
		err = s.moveHere(ctx, id, actor, as)
	}
	if err != nil {
		return nil, err
	}
	t, _, open, err := s.movedFrom(ctx, id)
	if err != nil || !open || t.Stage != store.TransferPublishing {
		return nil, err
	}
	held, release, err := s.holdKept(ctx, id)
	if errors.Is(err, errKeptBusy) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer release()
	publishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finalCommitTimeout+finalPublishTimeout)
	defer cancel()
	if unpublished = s.publishMoved(publishCtx, held); unpublished != nil {
		slog.Warn("scheduler: the last save of a session that left a removed machine is not on its branch", "run", id, "error", unpublished)
		s.publishTimeline(ctx, held.WorkspaceID, id, actor, events.TimelineNote,
			"The files of this session's last save could not be put on its branch: "+publicRunStatusReason(unpublished.Error()))
	}
	return unpublished, nil
}

// endOnRemovedMachine stops an open session whose machine a person removed:
// it ends here with its last save on its branch. It reports false for any
// other session, once the saved files of one that left are on its branch.
func (s *Scheduler) endOnRemovedMachine(ctx context.Context, id domain.RunID, actor domain.MemberID, by domain.RunID, allowed func() error) (bool, error) {
	if s.moves == nil {
		return false, nil
	}
	r, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return false, err
	}
	removed, err := s.onRemovedMachine(ctx, r)
	if err != nil {
		return false, err
	}
	if removed && allowed != nil {
		if err = allowed(); err != nil {
			return false, err
		}
	}
	_, err = s.saveFromRemovedMachine(ctx, id, actor, &endIntent{Kind: endKindEnding, Outcome: killedOutcome(by), Reason: killedReason(by), Actor: actor, Cause: memberCause(actor)})
	return removed && !r.Status.Terminal(), err
}

// closeOnRemovedMachine asks what may refuse the close spec of a session on a
// removed machine while it is open, and then has it leave.
func (s *Scheduler) closeOnRemovedMachine(ctx context.Context, id domain.RunID, spec *closeSpec) error {
	if s.moves == nil {
		return nil
	}
	r, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return err
	}
	removed, err := s.onRemovedMachine(ctx, r)
	if err != nil {
		return err
	}
	if removed {
		s.mu.Lock()
		err = s.closeRefusalLocked(ctx, id, *spec)
		s.mu.Unlock()
		if err != nil {
			return err
		}
		// Its review was asked about while it was open.
		spec.awaiting = nil
	}
	_, err = s.saveFromRemovedMachine(ctx, id, spec.actor, &endIntent{Kind: endKindEnding, Outcome: spec.outcome, Reason: spec.reason, Actor: spec.actor, Cause: spec.cause(), Accept: spec.accept})
	if err == nil && removed && !r.Status.Terminal() {
		spec.written()
	}
	return err
}

// saveBeforeDelete is saveFromRemovedMachine for a delete, after which nothing
// has the saved files but the session's branch. Where they are not there it
// is refused once, with the reason, and then goes on.
func (s *Scheduler) saveBeforeDelete(ctx context.Context, id domain.RunID, actor domain.MemberID) error {
	unpublished, err := s.saveFromRemovedMachine(ctx, id, actor, nil)
	if err != nil {
		return err
	}
	if unpublished == nil {
		_, work, _, readErr := s.movedFrom(ctx, id)
		if readErr != nil {
			return readErr
		}
		if work.Beside == "" {
			return nil
		}
		unpublished = fmt.Errorf("the branch moved and the saved files are in the session's private commit %s", work.Beside)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleteAnyway[id] {
		return nil
	}
	if s.deleteAnyway == nil {
		s.deleteAnyway = map[domain.RunID]bool{}
	}
	s.deleteAnyway[id] = true
	return fmt.Errorf("the files of session %s's last save could not be put on its branch, and are lost with it; delete it again to delete it all the same: %w", id, unpublished)
}

// endLeft ends entry's recorded end where its session is on a machine that
// was removed, which the end asks for nothing: the session leaves it with the
// outcome that end records. It reports false for any other session.
func (s *Scheduler) endLeft(entry *supervised, done chan struct{}) bool {
	if s.moves == nil {
		return false
	}
	ctx := context.WithoutCancel(s.superCtx)
	r, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return false
	}
	if removed, removedErr := s.onRemovedMachine(ctx, r); removedErr != nil || !removed {
		return false
	}
	if _, err = s.saveFromRemovedMachine(ctx, entry.runID, "", nil); err != nil {
		s.retryEnd(entry, err)
	}
	s.mu.Lock()
	entry.endDone = nil
	waits := s.runs[entry.runID] == entry && entry.end != nil
	s.mu.Unlock()
	if waits {
		s.publishSleep(entry)
	}
	close(done)
	return true
}

// Leaving reports whether run was leaving a removed machine as its move was
// cut short: its row is open, and only a resume that ends the move opens it.
func (s *Scheduler) Leaving(ctx context.Context, run domain.RunID) (bool, error) {
	t, _, open, err := s.movedFrom(ctx, run)
	return open && t.Stage == store.TransferLeaving, err
}

// finishMoves goes on with the moves an earlier server began, up to the
// saved files on their branches.
func (s *Scheduler) finishMoves(unpublished map[domain.RunID]string) {
	for id := range unpublished {
		s.goMove(func() {
			if _, err := s.saveFromRemovedMachine(s.superCtx, id, "", nil); err != nil {
				slog.Warn("scheduler: a session has not left its removed machine yet; its resume or end tries again", "run", id, "error", err)
			}
		})
	}
}

// endOnMachine records that the session ended with its machine, unless it
// had ended before. One that was ending already ends as that end says.
func (s *Scheduler) endOnMachine(ctx context.Context, id domain.RunID, reason string, ending *endIntent) error {
	s.mu.Lock()
	fresh, err := s.cfg.Store.GetRun(ctx, id)
	if err == nil && !fresh.Status.Terminal() {
		if ending != nil && ending.Kind == endKindEnding {
			err = s.transitionOutcomeLocked(ctx, id, fresh.WorkspaceID, fresh.Status, ending.Outcome, ending.Reason, ending.Actor, ending.Cause)
			if err == nil && ending.Accept && ending.Outcome == domain.RunCompleted {
				_, err = s.setReviewLocked(ctx, id, ending.Actor, nil, domain.ReviewAccepted, "", domain.ReviewReady, domain.ReviewLater)
			}
		} else {
			err = s.transitionLocked(ctx, id, fresh.WorkspaceID, fresh.Status, domain.RunInterrupted, reason, "")
		}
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
	if saved == (artifact.Digest{}) {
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
