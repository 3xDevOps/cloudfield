package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// DefaultRunReleaseAfter is aether-server's --run-release-after default.
const DefaultRunReleaseAfter = 48 * time.Hour

// endKindReleasing is the kind of an end that saves an open session's work
// and removes its sandbox, and leaves the session open where it was.
const endKindReleasing = "releasing"

// errReleasing answers a call that would start, wake or change a sandbox
// while its release runs.
var errReleasing = fmt.Errorf("%w: the session's sandbox is being released: Cloudfield is saving its work and removing the sandbox, and the session stays open", ErrInvalidTransition)

// requestFallback is the text of a withdrawn request that had none.
const requestFallback = "a request for permission"

const (
	releasedIdleNote      = "Released this session's sandbox: nobody had used the session since %s. "
	releasedAskedNote     = "Released this session's sandbox on request. "
	releasedDueNote       = "Released this session's sandbox: %s. "
	releasedDiskNote      = "Released this session's sandbox at its disk limit: it held %s. "
	releasedSavedNote     = "The session stays open, and its work is on branch %s; files git ignores, installed packages and running processes went with the sandbox."
	releasedKeptNote      = "The session stays open, and keeps its checkout, which holds work branch %s lacks."
	releasedConnsNote     = " Its open connections were closed."
	releasedWithdrawnNote = " The request %q was withdrawn, and the session waits for a person with its text."
	releasedResumeNote    = " A message or Resume starts a new sandbox."
	releasedLimitNote     = " Only a person's Resume starts a new sandbox; messages wait until then."
	withdrawnNoticeNote   = "The sandbox was released, so this request was withdrawn: %s. A message or Resume starts a new sandbox."
	withdrawnDiskNote     = "The sandbox was released at its disk limit, so this request was withdrawn: %s. Only a person's Resume starts a new sandbox."
)

// endingErrLocked answers a call that would start, wake or change entry's
// sandbox while its end or release runs. The caller holds Scheduler.mu.
func (e *supervised) endingErrLocked() error {
	if e.end.Kind == endKindReleasing {
		return errReleasing
	}
	return errEnding
}

// startAfterLocked answers a person's start of entry's session while its
// end or release runs. A release records that a new sandbox starts once it
// is done, and a Resume (resume) lifts the person's pause for it; one at
// the disk limit records only a Resume. The caller holds Scheduler.mu.
func (s *Scheduler) startAfterLocked(entry *supervised, resume bool) error {
	switch {
	case entry.end.Kind != endKindReleasing:
		return errEnding
	case entry.end.Disk && !resume:
		return fmt.Errorf("%w; only a person's Resume starts a new sandbox once that is done", errReleasing)
	}
	if err := s.recordStartAfterLocked(entry, resume); err != nil {
		return err
	}
	return fmt.Errorf("%w; a new sandbox starts once that is done", errReleasing)
}

// recordStartAfterLocked records that a new sandbox starts once entry's
// release, which runs, is done, and with resume that the person's pause is
// lifted: that start is not a person's, and a paused session refuses it.
// The caller holds Scheduler.mu.
func (s *Scheduler) recordStartAfterLocked(entry *supervised, resume bool) error {
	lift := resume && entry.personPaused
	if entry.end.StartAfter && !lift {
		return nil
	}
	recorded, next := entry.end, *entry.end
	next.StartAfter = true
	entry.end = &next
	entry.personPaused = entry.personPaused && !lift
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		entry.end, entry.personPaused = recorded, entry.personPaused || lift
		return fmt.Errorf("%w; recording that a new one starts after it failed: %w", errReleasing, err)
	}
	return nil
}

// startDuringEnd answers a person's start of run's session, a Resume with
// resume: nil unless its end or release runs.
func (s *Scheduler) startDuringEnd(run domain.RunID, resume bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[run]; entry != nil && entry.endingLocked() {
		return s.startAfterLocked(entry, resume)
	}
	return nil
}

// releasingLocked reports whether e's sandbox is being released. The caller
// holds Scheduler.mu.
func (e *supervised) releasingLocked() bool {
	return e.end != nil && e.end.Kind == endKindReleasing
}

// releasing reports whether entry's sandbox is being released.
func (s *Scheduler) releasing(entry *supervised) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return entry.releasingLocked()
}

// releaseHold names what keeps e's sandbox from being released whatever its
// clock says, empty when nothing does: work the agent does or waits for, a
// change of the sandbox under way, a spare, a session that is not open and a
// Background session. A request waiting on a person, a pause, a usage limit
// and an open connection hold nothing. The caller does not hold s.mu.
func (s *Scheduler) releaseHold(e *supervised) string {
	s.mu.Lock()
	hold := e.releaseHoldLocked()
	if hold == "" && s.heldLocked(e.runID) != nil {
		hold = "a hold by the operator"
	}
	s.mu.Unlock()
	if hold == "" && s.agentAtWork(e) {
		hold = "the agent's work"
	}
	return hold
}

// releaseHoldLocked is releaseHold but for agentAtWork's reading of the
// agent. The caller holds s.mu.
func (e *supervised) releaseHoldLocked() string {
	switch {
	case e.spare != nil:
		return "a spare session"
	case e.helper != nil:
		return "a subsession that runs beside its session, with no sandbox of its own"
	case e.sharesVMLocked():
		return "a subsession runs beside it, in its sandbox"
	case !e.status.Live():
		return "a session that is not open"
	case !e.launchMode.Interactive():
		return "a Background session"
	}
	if hold := e.changeHoldLocked(); hold != "" {
		return hold
	}
	if e.awake > e.conns {
		return "an operation in flight"
	}
	return ""
}

// changeHoldLocked names the change of e's sandbox under way, which no
// release interrupts, empty when none is. The caller holds s.mu.
func (e *supervised) changeHoldLocked() string {
	switch {
	case e.end != nil || e.endDone != nil || e.finalizing || e.killRequested || e.destroyPending || e.stopping || e.reportFinishing || e.exitObserved:
		return "an end under way"
	case e.starting != nil || e.waking != nil || e.resuming || e.sleeping || e.memorySaving > 0:
		return "a start or a sleep under way"
	case e.switching != "" || e.switchIntent != nil || e.moving || e.accountSwap != nil:
		return "a mode or account change under way"
	}
	return ""
}

// idleLocked reports whether nobody used e's session for RunReleaseAfter by
// now. The caller holds s.mu.
func (s *Scheduler) idleLocked(e *supervised, now time.Time) bool {
	after := s.cfg.RunReleaseAfter
	return after > 0 && !e.lastUsed.IsZero() && now.Sub(e.lastUsed) >= after
}

// markReleaseDue marks entry's sandbox due for release, for cause, ahead of
// every idle one: releaseIdle releases it while it is asleep and nothing
// holds it. A wake or a restart forgets the mark.
func (s *Scheduler) markReleaseDue(entry *supervised, cause string) {
	s.mu.Lock()
	if s.runs[entry.runID] == entry && !entry.gone && entry.end == nil {
		entry.releaseDue = cause
	}
	s.mu.Unlock()
}

// releaseIdle starts, off the supervisor loop, at most one release: of a
// sandbox the host sweep marked due and that still sleeps, the largest
// first, or else, while no end waits for drainOne, of the sandbox of the
// finished session whose timed release is due, or of the open session
// nobody used for longest, once RunReleaseAfter has passed: a session whose
// timed release is judged and does not start is still released as unused.
// None starts while an end or a
// release runs, nor at a poll where a server update applies: a release's
// boot is a start that would put it back, and the next server goes on with
// them. Each is judged again under its lifecycle lock before its release is
// recorded. A timed release that removed its sandbox runs releaseIdle again
// (sweepAfter), beside the supervisor loop's own calls: one runs at a time,
// so two never start a release each.
func (s *Scheduler) releaseIdle(ctx context.Context) {
	type candidate struct {
		e    *supervised
		cid  runtime.ID
		used time.Time
	}
	s.releaseSweepMu.Lock()
	defer s.releaseSweepMu.Unlock()
	now := time.Now().UTC()
	s.sampleTimedWork(now)
	var marked, idle []candidate
	var timed []*supervised
	s.mu.Lock()
	for _, e := range s.runs {
		if e.asleepSince.IsZero() {
			e.releaseDue = ""
		}
		switch {
		case e.endDone != nil:
			s.mu.Unlock()
			return
		case e.gone || e.end != nil:
		case e.releaseDue != "":
			marked = append(marked, candidate{e, e.containerID, e.lastUsed})
		default:
			if s.timedDueLocked(e, now) {
				timed = append(timed, e)
			}
			if s.idleLocked(e, now) {
				idle = append(idle, candidate{e, e.containerID, e.lastUsed})
			}
		}
	}
	waits, updates := s.nextEndLocked(nil) != nil, s.updates
	s.mu.Unlock()
	if len(marked)+len(timed)+len(idle) == 0 || updates != nil && updates.Waiting(ctx) {
		return
	}
	if len(marked) > 1 {
		var size map[runtime.ID]runtime.DiskParts
		if vms, ok := s.cfg.Runtime.(runtime.DiskUseRuntime); ok {
			var err error
			if size, err = vms.DiskUse(ctx); err != nil {
				slog.Warn("scheduler: measure the sandboxes due for release", "error", err)
			}
		}
		slices.SortFunc(marked, func(a, b candidate) int { return cmp.Compare(size[b.cid].Total(), size[a.cid].Total()) })
	}
	for _, c := range marked {
		if s.tryRelease(c.e, now) {
			return
		}
	}
	if waits {
		return
	}
	for _, e := range timed {
		if s.tryTimedRelease(ctx, e, now) {
			return
		}
	}
	slices.SortFunc(idle, func(a, b candidate) int { return a.used.Compare(b.used) })
	for _, c := range idle {
		if s.tryRelease(c.e, now) {
			return
		}
	}
}

// tryRelease starts the release of e's sandbox unless e's lifecycle lock is
// held or it is no longer due, and reports whether it did.
func (s *Scheduler) tryRelease(e *supervised, now time.Time) bool {
	if !e.lifecycleMu.TryLock() {
		return false
	}
	done, err := s.startRelease(e, "", func(*endIntent) error {
		if e.releaseDue != "" && !e.asleepSince.IsZero() || e.releaseDue == "" && s.idleLocked(e, now) {
			return nil
		}
		return fmt.Errorf("%w: the session was used since its release was due", ErrInvalidTransition)
	})
	if done == nil {
		e.lifecycleMu.Unlock()
	}
	if err != nil {
		slog.Debug("scheduler: an idle sandbox is not released", "run", e.runID, "error", err)
	}
	return done != nil
}

// startRelease records the release of entry's sandbox, for actor or, with
// none, for its clock or the host sweep's mark, and starts its job, which
// lets go of entry's lifecycle lock, held by the caller, once it stops. It
// records nothing, and the lock stays the caller's, for a session with no
// sandbox, one releaseHold holds, and one still, asked under Scheduler.mu,
// refuses: the first answers no done and no error.
func (s *Scheduler) startRelease(entry *supervised, actor domain.MemberID, still func(*endIntent) error) (<-chan struct{}, error) {
	if hold := s.releaseHold(entry); hold != "" {
		return nil, fmt.Errorf("%w: a sandbox is not released during %s", ErrInvalidTransition, hold)
	}
	s.mu.Lock()
	var refused error
	switch {
	case s.runs[entry.runID] != entry || entry.gone:
		s.mu.Unlock()
		return nil, nil
	case entry.end != nil:
		refused = entry.endingErrLocked()
	case entry.releaseHoldLocked() != "":
		refused = fmt.Errorf("%w: a sandbox is not released during %s", ErrInvalidTransition, entry.releaseHoldLocked())
	case s.superCtx.Err() != nil:
		refused = fmt.Errorf("release the sandbox of session %s: the server is stopping: %w", entry.runID, s.superCtx.Err())
	}
	intent := endIntent{Reason: entry.releaseDue, Actor: actor, LastUsed: entry.lastUsed}
	if refused == nil && still != nil {
		refused = still(&intent)
	}
	if refused != nil {
		s.mu.Unlock()
		return nil, refused
	}
	return s.recordReleaseLocked(entry, intent, s.runJob)
}

// releaseForDisk records the release of entry's sandbox, which reached its
// disk limit, for reason, and starts its job, which waits for entry's
// lifecycle lock. Only a change of the sandbox under way holds it off, and
// the guard asks again on its next check. A Background session, which no
// release leaves open with no sandbox, ends instead.
func (s *Scheduler) releaseForDisk(entry *supervised, reason string) {
	s.mu.Lock()
	if s.runs[entry.runID] != entry || entry.gone || entry.spare != nil || !entry.status.Live() || entry.changeHoldLocked() != "" || s.superCtx.Err() != nil {
		s.mu.Unlock()
		return
	}
	if entry.launchMode.Interactive() {
		if _, err := s.recordReleaseLocked(entry, endIntent{Reason: reason, Disk: true}, s.endJob); err != nil {
			slog.Warn("scheduler: release a sandbox at its disk limit", "run", entry.runID, "error", err)
		}
		return
	}
	s.mu.Unlock()
	if _, err := s.startEnd(entry, endIntent{Outcome: domain.RunFailed, Reason: domain.DiskLimitReasonPrefix + reason, Prefix: "wip: ", Disk: true}, nil); err != nil {
		slog.Warn("scheduler: end a Background session at its disk limit", "run", entry.runID, "error", err)
	}
}

// recordReleaseLocked records intent as entry's release, durably, and runs
// job for it on its own goroutine. The caller holds s.mu, which it lets go
// of.
func (s *Scheduler) recordReleaseLocked(entry *supervised, intent endIntent, job func(*supervised, chan struct{})) (<-chan struct{}, error) {
	intent.Kind, intent.Prefix, intent.Step = endKindReleasing, "wip: ", protocol.SandboxStepSave
	entry.end = &intent
	entry.finalizing, entry.releaseDue = true, ""
	err := s.writeSidecar(entry.sidecar())
	if err == nil {
		err = fsyncDir(s.cfg.StateDir)
	}
	if err != nil {
		entry.end, entry.finalizing = nil, false
		s.mu.Unlock()
		return nil, fmt.Errorf("scheduler: record the release of session %s: %w", entry.runID, err)
	}
	done := s.claimEndLocked(entry)
	s.wg.Add(1)
	s.mu.Unlock()
	s.publishSleep(entry)
	go func() {
		defer s.wg.Done()
		job(entry, done)
	}()
	return done, nil
}

// withdrawRequests withdraws the requests entry's session waits on a person
// for, as a move to another account does, before its release stops the
// agent, and returns the first text one of them had, requestFallback when
// none had any, and nothing when none waited. That text becomes the
// session's needs-input reason, so the session stays among those that need
// a person, and its next sandbox's line tells the agent.
func (s *Scheduler) withdrawRequests(ctx context.Context, entry *supervised) string {
	var cards []string
	for _, r := range s.ACPPending(entry.runID) {
		cards = append(cards, r.Title)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[entry.runID] != entry {
		return ""
	}
	var asked []string
	for _, r := range entry.pendingInputs {
		asked = append(asked, r.Title)
	}
	for _, r := range entry.sudo {
		asked = append(asked, r.input.Title)
	}
	asked = append(asked, cards...)
	if len(asked) == 0 {
		return ""
	}
	text := cmp.Or(append(asked, requestFallback)...)
	if r := []rune(text); len(r) > maxPublicRunStatusReason {
		text = string(r[:maxPublicRunStatusReason])
	}
	entry.inputPublishPending = entry.inputPublishPending || len(entry.pendingInputs) != 0
	entry.pendingInputs = nil
	dropSudoLocked(entry, "the session's sandbox was released, so this command's request was withdrawn")
	entry.withdrawn = text
	if err := s.transitionLocked(ctx, entry.runID, entry.workspaceID, entry.status, domain.RunNeedsAttention, needsInputReasonPrefix+text, ""); err != nil {
		slog.Warn("scheduler: show the request a release withdrew", "run", entry.runID, "error", err)
	}
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: record the request a release withdrew", "run", entry.runID, "error", err)
	}
	if err := s.publishPendingInputLocked(ctx, entry); err != nil {
		slog.Warn("scheduler: publish the requests a release withdrew", "run", entry.runID, "error", err)
	}
	return text
}

type releaseResult struct {
	began   time.Time
	conns   int
	removed bool
	saved   bool
}

// releaseDone leaves entry's session open with no sandbox once its release
// removed the sandbox, says so on the timeline, and reports whether entry's
// intent was still a release, and whether a person asked for a new sandbox
// while it ran.
func (s *Scheduler) releaseDone(ctx context.Context, entry *supervised, r *domain.Run, result releaseResult) (released, startAfter bool) {
	s.mu.Lock()
	if s.runs[entry.runID] != entry {
		s.mu.Unlock()
		return true, false
	}
	if entry.end == nil || entry.end.Kind != endKindReleasing {
		s.mu.Unlock()
		return false, false
	}
	intent, withdrawn, member := *entry.end, entry.withdrawn, entry.memberID
	var beside domain.RunID
	if entry.helper != nil {
		// A subsession whose tree a cleanup removed is a session like any
		// other from here: its next sandbox is its own.
		beside, entry.helper = entry.helper.host, nil
	}
	// The freeze was the release's; a person's pause stays.
	entry.end, entry.finalizing, entry.paused, entry.diskHeld = nil, false, false, false
	var why error
	if intent.Disk {
		why, entry.releasedFor = errors.New(intent.Reason), protocol.ReleasedForDisk
		if err := s.transitionLocked(ctx, entry.runID, entry.workspaceID, entry.status, domain.RunNeedsAttention, domain.DiskLimitReasonPrefix+intent.Reason, ""); err != nil {
			slog.Warn("scheduler: show that a session's sandbox was removed at its disk limit", "run", entry.runID, "error", err)
		}
	}
	s.sandboxGoneLocked(entry, why)
	s.mu.Unlock()
	s.noteUsage("released")
	entry.branchMu.Lock()
	entry.branchFinal = false
	entry.branchMu.Unlock()
	s.removeSandboxFiles(entry.runID)
	s.touchRunCache(member, entry.runID, entry.workspaceID)
	s.publishSleep(entry)

	note := fmt.Sprintf(releasedIdleNote, intent.LastUsed.UTC().Format("2006-01-02 15:04 MST"))
	switch {
	case beside != "":
		s.publishAgentNote(ctx, entry.workspaceID, entry.runID, "", fmt.Sprintf(helperCleanedNote, beside, intent.Reason))
		return true, intent.StartAfter
	case intent.Disk:
		note = fmt.Sprintf(releasedDiskNote, intent.Reason)
	case intent.Actor != "":
		note = releasedAskedNote
	case intent.Reason != "":
		note = fmt.Sprintf(releasedDueNote, intent.Reason)
	}
	if intent.Park != nil || intent.Captured != nil {
		note += "The session stays open."
	} else if r != nil {
		said := releasedSavedNote
		if !result.removed || !result.saved {
			said = releasedKeptNote
		}
		note += fmt.Sprintf(said, r.Branch)
	}
	if result.conns > 0 {
		note += releasedConnsNote
	}
	if withdrawn != "" {
		note += fmt.Sprintf(releasedWithdrawnNote, withdrawn)
	}
	resume := releasedResumeNote
	if intent.Disk {
		resume = releasedLimitNote
	}
	s.publishAgentNote(ctx, entry.workspaceID, entry.runID, intent.Actor, note+resume)
	s.logRelease(entry.runID, intent, !result.removed || intent.Park != nil, result.began)
	return true, intent.StartAfter
}

func (s *Scheduler) logRelease(run domain.RunID, intent endIntent, kept bool, began time.Time) {
	duration := time.Since(began).Milliseconds()
	if t := intent.Timed; t != nil {
		s.logTimed("done", run, t.Rule, t.Due, "kept", kept, "duration_ms", duration)
		return
	}
	cause := "idle"
	switch {
	case intent.Disk:
		cause = "disk_limit"
	case intent.Actor != "":
		cause = "requested"
	case intent.Reason != "":
		cause = "low_disk"
	}
	slog.Info("scheduler: sandbox release done", "run", run, "cause", cause, "kept", kept, "duration_ms", duration)
}

// startAfterRelease builds a new sandbox for entry's session, as a person's
// use would, once its release is done; after a release at the disk limit,
// which records only a Resume, as that Resume.
func (s *Scheduler) startAfterRelease(entry *supervised) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.superCtx.Err() != nil {
		return
	}
	ctx := s.superCtx
	if entry.releasedFor == protocol.ReleasedForDisk {
		ctx = context.WithValue(ctx, resuming{}, true)
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if err := s.wake(ctx, entry); err != nil {
			slog.Info("scheduler: the sandbox asked for during a release did not start", "run", entry.runID, "error", err)
		}
	}()
}

// takeWithdrawn is the request entry's last release withdrew, empty when
// none, which only the first new sandbox's line says.
func (s *Scheduler) takeWithdrawn(run domain.RunID) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil {
		return ""
	}
	text := entry.withdrawn
	entry.withdrawn = ""
	return text
}
