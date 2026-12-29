package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	maxHoldReason = 200
	// holdFreezeWait bounds a hold's wait for another operation on the
	// session to finish.
	holdFreezeWait = 10 * time.Second
	// holdRuntimeWait bounds the freeze of one session, so a runtime that
	// does not answer holds up no other.
	holdRuntimeWait = 30 * time.Second
	// operatorAuditWait bounds an audit write that outlives its request.
	operatorAuditWait = 10 * time.Second
)

// HeldError refuses to wake, thaw, build or reopen a session the server's
// operator holds.
type HeldError struct{ Hold store.RunHold }

func (e *HeldError) Error() string {
	if e.Hold.Source == store.HoldDetector {
		return heldNote(e.Hold) + ". An admin can resume it."
	}
	return heldNote(e.Hold) + ". Only the operator can resume it."
}

func (e *HeldError) Is(target error) bool { return target == ErrInvalidTransition }

func heldNote(h store.RunHold) string { return "Paused by the operator: " + h.Reason }

type adminResume struct{}

// WithAdminResume marks ctx as an admin's resume that hold, which a
// detector caused, lets through; a hold set since does not. Its caller
// ends the hold with ReleaseOperatorHold once the resume has succeeded, so
// a resume that fails leaves the hold.
func WithAdminResume(ctx context.Context, hold store.RunHold) context.Context {
	return context.WithValue(ctx, adminResume{}, hold)
}

// AdminResume is the hold ctx's WithAdminResume names.
func AdminResume(ctx context.Context) (store.RunHold, bool) {
	hold, ok := ctx.Value(adminResume{}).(store.RunHold)
	return hold, ok
}

// sameHold tells a hold from one that replaced it.
func sameHold(a, b store.RunHold) bool { return a.Run == b.Run && a.Rev == b.Rev }

// OperatorHold is the operator's hold on run, if it has one.
func (s *Scheduler) OperatorHold(run domain.RunID) (store.RunHold, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, ok := s.operatorHolds[run]
	return h, ok
}

// OperatorHolds lists every hold, oldest first.
func (s *Scheduler) OperatorHolds() []store.RunHold {
	s.mu.Lock()
	defer s.mu.Unlock()
	holds := make([]store.RunHold, 0, len(s.operatorHolds))
	for _, h := range s.operatorHolds {
		holds = append(holds, h)
	}
	slices.SortFunc(holds, func(a, b store.RunHold) int {
		if c := a.At.Compare(b.At); c != 0 {
			return c
		}
		return strings.Compare(string(a.Run), string(b.Run))
	})
	return holds
}

// heldLocked is the refusal for a session the operator holds, nil for one
// that is free. The caller holds s.mu.
func (s *Scheduler) heldLocked(run domain.RunID) *HeldError {
	if h, ok := s.operatorHolds[run]; ok {
		return &HeldError{Hold: h}
	}
	return nil
}

// heldForLocked is heldLocked for the caller of ctx: an admin's resume
// passes a hold a detector caused. The caller holds s.mu.
func (s *Scheduler) heldForLocked(ctx context.Context, run domain.RunID) *HeldError {
	held := s.heldLocked(run)
	if held == nil || held.Hold.Source != store.HoldDetector {
		return held
	}
	if allowed, ok := AdminResume(ctx); ok && sameHold(allowed, held.Hold) {
		return nil
	}
	return held
}

func (s *Scheduler) checkOperatorHold(ctx context.Context, run domain.RunID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if held := s.heldForLocked(ctx, run); held != nil {
		return held
	}
	return nil
}

// operatorNoteLocked is the operator's reason run shows: its hold's, which
// an ended session shows too, or its pause's while that lasts. entry is
// nil for a session with no record. The caller holds s.mu.
func (s *Scheduler) operatorNoteLocked(run domain.RunID, entry *supervised) string {
	if h, ok := s.operatorHolds[run]; ok {
		return heldNote(h)
	}
	if entry != nil && entry.personPaused {
		return entry.pauseNote
	}
	return ""
}

// showOperatorNote publishes run's status again, so a connected client
// reads the reason that changed.
func (s *Scheduler) showOperatorNote(ctx context.Context, run domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[run]; entry != nil {
		if err := s.refreshActivityLocked(context.WithoutCancel(ctx), entry); err != nil {
			slog.Warn("scheduler: show the operator's reason on a session", "run", run, "error", err)
		}
	}
}

// ErrHoldNotFrozen is a hold that is recorded, on a session whose sandbox
// is not frozen yet because it is starting, waking or busy with another
// operation. The same call again freezes it, and so does the next sweep.
var ErrHoldNotFrozen = errors.New("the hold is recorded, but the session's sandbox is not frozen yet; send the hold again")

// awaitRecovery waits until the sessions a restart left are known: before
// that a session with a running sandbox reads as one with none.
func (s *Scheduler) awaitRecovery(ctx context.Context) error {
	select {
	case <-s.RecoveryReady():
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait for the server to recover its sessions: %w", ctx.Err())
	}
}

// checkShownReason refuses a reason a session's members could not read as
// one line.
func checkShownReason(reason string) error {
	if reason == "" || len(reason) > maxHoldReason || !utf8.ValidString(reason) || strings.ContainsFunc(reason, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return fmt.Errorf("%w: reason must be 1 to %d bytes of text on one line", ErrInvalidTransition, maxHoldReason)
	}
	return nil
}

// HoldForOperator records the operator's hold on run and freezes its
// sandbox in memory as a member's pause does. A session that is asleep, has
// no sandbox or has ended is held on its record alone. Until the hold is
// released nothing wakes, thaws, builds or reopens the session.
func (s *Scheduler) HoldForOperator(ctx context.Context, run domain.RunID, source, reason string) error {
	reason = strings.TrimSpace(reason)
	switch {
	case s.cfg.Holds == nil:
		return errors.New("scheduler: no store for operator holds")
	case source != store.HoldProvider && source != store.HoldDetector:
		return fmt.Errorf("%w: source must be %q or %q", ErrInvalidTransition, store.HoldProvider, store.HoldDetector)
	}
	if err := checkShownReason(reason); err != nil {
		return err
	}
	if err := s.awaitRecovery(ctx); err != nil {
		return err
	}
	// Read as recovery reads rows: a launch that has written this one has
	// queued it by the time the lock is given.
	s.launchRows.Lock()
	r, err := s.cfg.Store.GetRun(ctx, run)
	s.launchRows.Unlock()
	if err != nil {
		return err
	}
	s.operatorHoldMu.Lock()
	defer s.operatorHoldMu.Unlock()
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	// A member's pause under way is theirs once it ends, so whose pause it
	// is is read with no other operation on the session running.
	idle := entry == nil
	if entry != nil {
		wait, stop := context.WithTimeout(ctx, holdFreezeWait)
		idle = entry.lockLifecycle(wait) == nil
		stop()
	}
	h, err := s.recordHold(ctx, r, entry, source, reason)
	if entry != nil && idle {
		entry.lifecycleMu.Unlock()
	}
	switch {
	case err != nil:
		return err
	case !idle:
		return fmt.Errorf("%w: the session is busy with another operation", ErrHoldNotFrozen)
	}
	paused, err := s.freezeHeld(ctx, run)
	if err != nil {
		return err
	}
	if !paused {
		s.publishTimeline(ctx, r.WorkspaceID, run, "", events.TimelinePause, "")
	}
	s.publishTimeline(ctx, r.WorkspaceID, run, "", events.TimelineNote, heldNote(h))
	s.showOperatorNote(ctx, run)
	return nil
}

// recordHold stores the hold on r and its audit entry, and keeps it in
// memory. A pause its member made before the hold stays theirs: every
// other pause of a held session is the hold's, which its release ends.
func (s *Scheduler) recordHold(ctx context.Context, r *domain.Run, entry *supervised, source, reason string) (store.RunHold, error) {
	s.mu.Lock()
	before, held := s.operatorHolds[r.ID]
	froze := before.Froze
	if !held {
		froze = entry == nil || !entry.personPaused && entry.memberPausing == 0
	}
	s.mu.Unlock()
	if held && before.Source == store.HoldProvider && source == store.HoldDetector {
		return store.RunHold{}, fmt.Errorf("%w: the session is already held for a provider's report", ErrInvalidTransition)
	}
	h := store.RunHold{Run: r.ID, Source: source, Reason: reason, At: s.cfg.Now().UTC(), Froze: froze}
	audit := holdAudit(h.At, HoldActor{}, "operator.hold", r, source, reason)
	if err := s.cfg.Holds.HoldRun(ctx, h, audit); err != nil {
		return store.RunHold{}, err
	}
	h.Rev = audit.Seq
	s.mu.Lock()
	s.operatorHolds[r.ID] = h
	s.mu.Unlock()
	return h, nil
}

// FreezeHeld freezes run's sandbox again if the operator still holds it,
// so an admin's resume that did not end the hold leaves nothing running.
func (s *Scheduler) FreezeHeld(ctx context.Context, run domain.RunID) error {
	s.operatorHoldMu.Lock()
	defer s.operatorHoldMu.Unlock()
	if _, held := s.OperatorHold(run); !held {
		return nil
	}
	_, err := s.freezeHeld(ctx, run)
	s.showOperatorNote(ctx, run)
	return err
}

// Recovery can precede the worker link, so asleepRunning alone cannot
// tell whether a sleeping worker guest still needs to be paused.
func (s *Scheduler) workerHoldPendingLocked(e *supervised) bool {
	return !e.asleepSince.IsZero() && !e.asleepHalted && s.warmWakeOnly(e.containerID)
}

// freezeHeld freezes the running sandbox of held session run, and makes a
// pause that is not its member's the hold's own, which no guard thaws.
// paused is set when this call froze the sandbox. A session that is
// starting or waking was let in before the hold: it is not stopped half
// way, and the answer is ErrHoldNotFrozen until it runs and is frozen.
func (s *Scheduler) freezeHeld(ctx context.Context, run domain.RunID) (paused bool, err error) {
	ctx, stop := context.WithTimeout(ctx, holdRuntimeWait)
	defer stop()
	s.mu.Lock()
	entry := s.runs[run]
	launching := s.pending[run] != nil
	s.mu.Unlock()
	switch {
	case launching:
		return false, fmt.Errorf("%w: the session is being launched", ErrHoldNotFrozen)
	case entry == nil:
		return false, nil
	}
	wait, waited := context.WithTimeout(ctx, holdFreezeWait)
	err = entry.lockLifecycle(wait)
	waited()
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrHoldNotFrozen, err)
	}
	unproved := s.confirmPause(ctx, entry)
	s.mu.Lock()
	live := s.runs[run] == entry && !entry.status.Terminal()
	busy := live && (entry.waking != nil || entry.starting != nil)
	awake := live && !entry.gone && entry.asleepSince.IsZero() && !entry.paused
	worker := live && !entry.gone && s.workerHoldPendingLocked(entry)
	cid := entry.containerID
	s.mu.Unlock()
	if worker && !busy && unproved == nil {
		unproved = s.haltSleepingVM(ctx, entry, cid)
	}
	entry.lifecycleMu.Unlock()
	switch {
	case unproved != nil:
		return false, fmt.Errorf("%w: the runtime has not answered its pause: %w", ErrHoldNotFrozen, unproved)
	case busy:
		return false, fmt.Errorf("%w: the session is starting or waking", ErrHoldNotFrozen)
	case awake:
		if err = s.Pause(ctx, run, ""); err != nil {
			return false, fmt.Errorf("%w: %w", ErrHoldNotFrozen, err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, held := s.operatorHolds[run]; held && s.runs[run] == entry && entry.pausedAwake() && !entry.personPaused {
		entry.personPaused, entry.diskHeld = true, false
		if err = s.writeSidecar(entry.sidecar()); err != nil {
			return awake, fmt.Errorf("scheduler: persist the pause of held session %s: %w", run, err)
		}
	}
	return awake, nil
}

// enforceOperatorHolds reads the stored holds again, which drops the hold
// of a session that was deleted, and freezes every held session found
// running: one that was starting when it was held, or that a restart or a
// cut request left awake.
func (s *Scheduler) enforceOperatorHolds(ctx context.Context) {
	if s.cfg.Holds == nil {
		return
	}
	s.operatorHoldMu.Lock()
	s.mu.Lock()
	evictions := s.holdEvictions
	s.mu.Unlock()
	read, stop := context.WithTimeout(ctx, operatorAuditWait)
	holds, err := s.cfg.Holds.RunHolds(read)
	stop()
	if err != nil {
		s.operatorHoldMu.Unlock()
		slog.Warn("scheduler: read the operator's holds", "error", err)
		return
	}
	s.mu.Lock()
	// A session deleted during the read may still be in it: that read is
	// left to the next sweep.
	if s.holdEvictions == evictions {
		clear(s.operatorHolds)
		for _, h := range holds {
			s.operatorHolds[h.Run] = h
		}
	}
	var awake []domain.RunID
	for _, h := range s.operatorHolds {
		e := s.runs[h.Run]
		if e == nil || e.status.Terminal() || e.gone || e.endingLocked() || e.finalizing {
			continue
		}
		if e.asleepSince.IsZero() && (!e.paused || e.pausing) || s.workerHoldPendingLocked(e) {
			awake = append(awake, h.Run)
		}
	}
	s.mu.Unlock()
	s.operatorHoldMu.Unlock()
	// Each freeze has its own time and none keeps the holds locked, so a
	// runtime that does not answer for one session holds up no other
	// hold or release.
	for _, run := range awake {
		paused, freezeErr := s.freezeHeld(ctx, run)
		if freezeErr != nil {
			slog.Warn("scheduler: freeze a held session", "run", run, "error", freezeErr)
			continue
		}
		s.mu.Lock()
		_, held := s.operatorHolds[run]
		entry := s.runs[run]
		s.mu.Unlock()
		if !held && paused && entry != nil {
			// Released while this froze it.
			if err = s.thaw(ctx, entry, ""); err != nil && !errors.Is(err, errNotPaused) {
				slog.Warn("scheduler: resume a session released while it was frozen", "run", run, "error", err)
			}
			continue
		}
		s.showOperatorNote(ctx, run)
	}
}

// sweepHolds proves pauses and freezes held sessions off the supervisor
// loop, one sweep at a time.
func (s *Scheduler) sweepHolds(ctx context.Context) {
	if !s.holdSweepMu.TryLock() {
		return
	}
	defer s.holdSweepMu.Unlock()
	s.confirmPauses(ctx)
	s.enforceOperatorHolds(ctx)
}

// ReleaseOperatorHold ends the hold on run. With no actor it is the
// operator's release, which takes any hold and needs a reason; an actor is
// an admin whose resume of the session has succeeded, who ends only a hold
// a detector caused. The operator's release thaws a sandbox the hold froze
// and leaves one its member had paused.
func (s *Scheduler) ReleaseOperatorHold(ctx context.Context, run domain.RunID, admin HoldActor, reason string) error {
	actor := admin.Member
	reason = strings.TrimSpace(reason)
	if s.cfg.Holds == nil {
		return errors.New("scheduler: no store for operator holds")
	}
	if actor == "" && (reason == "" || len(reason) > maxHoldReason || !utf8.ValidString(reason)) {
		return fmt.Errorf("%w: reason must be 1 to %d bytes of text", ErrInvalidTransition, maxHoldReason)
	}
	if err := s.awaitRecovery(ctx); err != nil {
		return err
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	s.operatorHoldMu.Lock()
	defer s.operatorHoldMu.Unlock()
	h, held := s.OperatorHold(run)
	switch {
	case !held:
		return fmt.Errorf("%w: the session is not held", ErrInvalidTransition)
	case actor != "" && (h.Source != store.HoldDetector || !sameHold(h, admin.Hold)):
		return &HeldError{Hold: h}
	}
	if err = s.cfg.Holds.ReleaseRunHold(ctx, run, holdAudit(s.cfg.Now().UTC(), admin, "operator.release", r, h.Source, reason)); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.operatorHolds, run)
	entry := s.runs[run]
	frozen := entry != nil && entry.pausedAwake()
	// The sandbox the hold froze was removed since: its pause goes with
	// the hold, so the session's next use builds one.
	var pauseErr error
	if h.Froze && actor == "" && entry != nil && s.runs[run] == entry && entry.gone && entry.personPaused {
		entry.personPaused = false
		if pauseErr = s.writeSidecar(entry.sidecar()); pauseErr != nil {
			entry.personPaused = true
		}
	}
	paused := entry != nil && entry.personPaused
	s.mu.Unlock()
	defer s.showOperatorNote(ctx, run)
	switch {
	case pauseErr != nil:
		return fmt.Errorf("the hold on session %s is released, but its pause is not ended; resume the session: %w", run, pauseErr)
	case !frozen && !paused:
		s.publishTimeline(ctx, r.WorkspaceID, run, actor, events.TimelineResume, "")
		return nil
	case !frozen || !h.Froze:
		return nil
	}
	if err = s.thaw(ctx, entry, ""); err != nil && !errors.Is(err, errNotPaused) {
		return fmt.Errorf("the hold is released, but the session's sandbox is still paused; resume the session: %w", err)
	}
	return nil
}

// PauseUnattended pauses run for the operator as its member would: its
// sandbox is frozen in memory, the session shows reason, and any member who
// may steer it resumes it. It takes only an awake session with a running
// sandbox that the operator does not hold. The audit entry is written
// before the freeze and finished after it, so neither a cut request nor a
// restart leaves a pause unrecorded.
func (s *Scheduler) PauseUnattended(ctx context.Context, run domain.RunID, reason string) error {
	reason = strings.TrimSpace(reason)
	if s.cfg.Holds == nil {
		return errors.New("scheduler: no store for operator pauses")
	}
	if err := checkShownReason(reason); err != nil {
		return err
	}
	if err := s.awaitRecovery(ctx); err != nil {
		return err
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	s.operatorHoldMu.Lock()
	defer s.operatorHoldMu.Unlock()
	s.mu.Lock()
	entry := s.runs[run]
	held := s.heldLocked(run)
	awake := entry != nil && !entry.gone && entry.asleepSince.IsZero() && !entry.paused && entry.starting == nil && !entry.status.Terminal()
	s.mu.Unlock()
	switch {
	case held != nil:
		return held
	case !awake:
		return fmt.Errorf("%w: the session has no running sandbox to pause", ErrInvalidTransition)
	}
	audit := &store.AuditEntry{At: s.cfg.Now().UTC(), Via: "operator", Method: "operator.pause", WorkspaceID: string(r.WorkspaceID),
		Target: fmt.Sprintf("%s reason=%q", run, reason), Security: true, Pending: true}
	if err = s.cfg.Holds.AddAudit(ctx, audit); err != nil {
		return err
	}
	note := "Paused by the operator: " + reason + ". Resume the session to continue."
	pauseErr := s.Pause(ctx, run, "")
	if pauseErr == nil {
		s.mu.Lock()
		if s.runs[run] == entry && entry.pausedAwake() {
			entry.personPaused, entry.diskHeld, entry.pauseNote = true, false, note
			if pauseErr = s.writeSidecar(entry.sidecar()); pauseErr != nil {
				pauseErr = fmt.Errorf("scheduler: persist the pause of session %s: %w", run, pauseErr)
			}
		}
		s.mu.Unlock()
	}
	if pauseErr != nil {
		audit.Code = protocol.CodeInternal
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), operatorAuditWait)
	defer cancel()
	auditErr := s.cfg.Holds.FinishAudit(auditCtx, audit.Seq, audit)
	switch {
	case errors.Is(pauseErr, errStarting):
		return errors.Join(fmt.Errorf("%w: %w", ErrInvalidTransition, pauseErr), auditErr)
	case pauseErr != nil:
		return errors.Join(pauseErr, auditErr)
	}
	s.publishTimeline(ctx, r.WorkspaceID, run, "", events.TimelineNote, note)
	s.showOperatorNote(ctx, run)
	return auditErr
}

// HoldActor is the admin whose resume ends a detector's hold, how their
// call arrived and the hold that resume was let through, which is the
// only one it ends. The zero value is the operator.
type HoldActor struct {
	Member                   domain.MemberID
	Via, ConnectorID, Client string
	Hold                     store.RunHold
}

func holdAudit(at time.Time, actor HoldActor, method string, r *domain.Run, source, reason string) *store.AuditEntry {
	return &store.AuditEntry{At: at, Member: actor.Member, Via: cmp.Or(actor.Via, "operator"), ConnectorID: actor.ConnectorID, Client: actor.Client,
		Method: method, WorkspaceID: string(r.WorkspaceID), Target: fmt.Sprintf("%s source=%s reason=%q", r.ID, source, reason), Security: true}
}
