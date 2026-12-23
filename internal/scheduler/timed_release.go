package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// WorkProof proves that the work in a sandbox is kept outside it.
type WorkProof interface {
	// Prove answers nil only once the server holds, for every tree in
	// run's sandbox, a copy of its work made since the sandbox last ran. A
	// timed release calls it after its commit and publish, and removes
	// nothing on an error.
	Prove(ctx context.Context, run domain.RunID, sandbox runtime.ID) error
}

// ReturnProof says whether a session whose sandbox was released gets its
// next one.
type ReturnProof interface {
	// ReturnWaits answers nil only when a start of run's next sandbox that
	// is refused for room waits and is tried again.
	ReturnWaits(ctx context.Context, run domain.RunID) error
}

const (
	timedFinished = "finished"
	timedHelper   = "helper"

	// timedRecheck is how long a sandbox past its time that something
	// holds waits to be judged again, and timedRetry how long one whose
	// work was not proven waits.
	timedRecheck = time.Minute
	timedRetry   = time.Hour

	timedFinishedReason = "its agent had finished, and nobody had used the session since"
	timedHelperReason   = "its parent's agent had read its report"
)

// timedClock is what a session's timed release counts from, zero while its
// agent has not reported finished. Finished is when that report made the
// session finished, Used the session's last use and Work the last work in
// its sandbox that is nobody's use: bytes on a connection and a busy guest.
// Due is the time the last check worked out and Rule the rule it used.
// Retry is when a release that was not proven is tried again. Seen is set
// only in the record of a sandbox that is awake: when it was written.
type timedClock struct {
	Finished time.Time `json:"finished,omitzero"`
	Used     time.Time `json:"used,omitzero"`
	Work     time.Time `json:"work,omitzero"`
	Due      time.Time `json:"due,omitzero"`
	Rule     string    `json:"rule,omitempty"`
	Retry    time.Time `json:"retry,omitzero"`
	Seen     time.Time `json:"seen,omitzero"`
}

// timedIntent marks a release as a timed one: the rule, the time it was
// due, and the sandbox and its sleep as the check saw them, which the
// release reads again before it removes anything.
type timedIntent struct {
	Rule    string    `json:"rule"`
	Due     time.Time `json:"due"`
	Sandbox string    `json:"sandbox"`
	Asleep  time.Time `json:"asleep"`
}

// timedFacts are what one check of a timed release knows of a session.
type timedFacts struct {
	// after is the rule's time, zero when the rule is off, and base the
	// latest of the report or its reading, the last use and the last work.
	after time.Duration
	base  time.Time

	live, interactive, spare, personPaused bool
	activity                               domain.RunActivity

	asleep   bool
	change   string
	requests int

	conversation, isolated bool

	proof bool

	returns bool
	latch   string
}

// judgeTimed answers when the rule lets a finished session's sandbox go,
// zero for a session that is not finished or a rule that is off, and for
// one past that time what holds it: the first of the six conditions that
// fails, empty when all hold.
func judgeTimed(f timedFacts, now time.Time) (due time.Time, hold string) {
	if f.after <= 0 || !f.live || f.activity != domain.ActivityFinished || f.base.IsZero() {
		return time.Time{}, ""
	}
	if due = f.base.Add(f.after); now.Before(due) {
		return due, ""
	}
	switch {
	case !f.interactive:
		hold = "F1: a Background session"
	case f.spare:
		hold = "F1: a spare session"
	case f.personPaused:
		hold = "F1: a person paused the session"
	case !f.asleep:
		hold = "F3: the sandbox is awake"
	case f.change != "":
		hold = "F3: " + f.change
	case f.requests > 0:
		hold = "F3: a request waits for a person"
	case !f.conversation:
		hold = "F4: no recorded conversation the agent can reopen"
	case f.isolated:
		hold = "F4: an Isolated session's conversation goes with its sandbox"
	case !f.proof:
		hold = "F5: this server cannot prove that the work is saved"
	case f.latch != "":
		hold = "F6: " + f.latch
	case !f.returns:
		hold = "F6: this server cannot tell that a refused start waits and is retried"
	}
	return due, hold
}

// latest is the latest of times.
func latest(times ...time.Time) time.Time {
	var last time.Time
	for _, t := range times {
		if t.After(last) {
			last = t
		}
	}
	return last
}

// logTimed writes one line of the record scripts/release-proof.sh reads:
// what is due when run's sandbox is to go, held when something keeps it
// past that time, done when it went and off when the session is no longer
// finished.
func (s *Scheduler) logTimed(what string, run domain.RunID, rule string, due time.Time, more ...any) {
	slog.Info("scheduler: timed release "+what, append([]any{"run", run, "rule", rule, "due", due, "due_unix", due.Unix(), "at_unix", s.cfg.Now().Unix()}, more...)...)
}

// timedOffLocked drops the time e's sandbox was due, and says so in the
// record: its session is no longer finished, the rule no longer covers it,
// or something else ends or releases it. The caller holds s.mu.
func (s *Scheduler) timedOffLocked(e *supervised) {
	if !e.timed.Due.IsZero() {
		s.logTimed("off", e.runID, e.timed.Rule, e.timed.Due)
		e.timed.Due, e.timedHold = time.Time{}, ""
	}
}

// timedOn reports whether a timed release is set.
func (s *Scheduler) timedOn() bool {
	return s.cfg.FinishedReleaseAfter > 0 || s.cfg.HelperReleaseAfter > 0
}

// NoteWork records that bytes crossed one of run's connections. They are
// work, which holds a timed release off and, where one is set, does not
// count as a use of the session.
func (s *Scheduler) NoteWork(run domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.runs[run]
	switch now := time.Now().UTC(); {
	case e == nil:
	case s.timedOn():
		s.noteWorkLocked(e, now)
	default:
		noteUseLocked(e, now)
	}
}

// noteWorkLocked moves e's last work up to at. The caller holds s.mu.
func (s *Scheduler) noteWorkLocked(e *supervised, at time.Time) {
	if at.After(e.timed.Work) {
		e.timed.Work = at
		s.keepTimedLocked(e)
	}
}

// keepTimedLocked writes the clock of a finished session whose sandbox
// sleeps as it moves, so that no restart forgets it. The clock of one whose
// sandbox is awake moves often, and flushTimedLocked writes it at each
// pass. The caller holds s.mu.
func (s *Scheduler) keepTimedLocked(e *supervised) {
	if !e.asleepSince.IsZero() {
		s.flushTimedLocked(e)
	}
}

// flushTimedLocked writes the clock of a finished session: of one whose
// sandbox sleeps when it differs from the one last written, and of one
// whose sandbox is awake every time, since the write's own time is what a
// restart counts its unknown work from. The caller holds s.mu.
func (s *Scheduler) flushTimedLocked(e *supervised) {
	if e.timed.Finished.IsZero() {
		return
	}
	clock := e.timed
	clock.Used = e.lastUsed
	if clock == e.timedKept && !e.asleepSince.IsZero() {
		return
	}
	if err := s.writeSidecar(e.sidecar()); err != nil {
		slog.Warn("scheduler: record the clock of a timed release", "run", e.runID, "error", err)
		return
	}
	e.timedKept = clock
}

// timedActivityLocked starts e's clock when its activity becomes finished
// and stops it when it becomes anything else. The caller holds s.mu, before
// it sets the activity.
func (s *Scheduler) timedActivityLocked(e *supervised, to domain.RunActivity, now time.Time) {
	switch {
	case !s.timedOn():
	case to != domain.ActivityFinished:
		s.timedOffLocked(e)
		e.timed, e.timedHold, e.timedCheck = timedClock{Work: e.timed.Work}, "", time.Time{}
	case e.activity != domain.ActivityFinished || e.timed.Finished.IsZero():
		e.timed, e.timedHold, e.timedCheck = timedClock{Finished: now, Work: e.timed.Work}, "", time.Time{}
	}
}

// seedTimed is the clock the record of r starts from: the one its file
// holds, which no restart moves. A finished session with no clock, which a
// server with no timed release left or one that stopped before its first
// pass, starts now. A sandbox that was awake when the last server stopped
// may have worked after its record was last written, which is at most pass,
// the time between two passes, before that stop: its last work reads as
// that late, and as now when the record does not say when it was written.
func seedTimed(on bool, r *domain.Run, sc sidecar, now time.Time, pass time.Duration) timedClock {
	if !on || !r.Status.Live() || r.Activity != domain.ActivityFinished {
		return timedClock{}
	}
	c := sc.Timed
	seen := c.Seen
	c.Seen = time.Time{}
	switch {
	case c.Finished.IsZero():
		c.Finished = now
	case sc.AsleepSince != nil:
	case seen.IsZero():
		c.Work = now
	default:
		c.Work = latest(c.Work, seen.Add(pass))
	}
	return c
}

// timedDueLocked reports whether e's timed release is to be judged now:
// its time was never worked out, what it counts from moved since, or the
// time has come. The caller holds s.mu.
func (s *Scheduler) timedDueLocked(e *supervised, now time.Time) bool {
	c := e.timed
	if c.Finished.IsZero() || e.gone || e.containerID == "" || now.Before(c.Retry) || now.Before(e.timedCheck) {
		return false
	}
	return c.Due.IsZero() || !e.timedBase.Equal(latest(c.Finished, e.lastUsed, c.Work)) || !now.Before(c.Due)
}

// timedRead is what a check of a timed release reads outside s.mu.
type timedRead struct {
	rule     string
	after    time.Duration
	handed   time.Time
	session  string
	resumes  bool
	isolated bool
	cards    int
}

// readTimed reads e's row for the rule its sandbox is on. A subsession is
// on the helper rule, counted from when its parent's agent read its latest
// report, and one whose report was not read waits the finished time.
func (s *Scheduler) readTimed(ctx context.Context, e *supervised) (timedRead, error) {
	run, err := s.cfg.Store.GetRun(ctx, e.runID)
	if err != nil {
		return timedRead{}, fmt.Errorf("read the session: %w", err)
	}
	r := timedRead{
		rule: timedFinished, after: s.cfg.FinishedReleaseAfter,
		session: run.HarnessSessionID, resumes: s.resumes(run.Harness), isolated: run.Permission == domain.PermissionIsolated,
	}
	if run.OutcomeHeld() {
		r.rule = timedHelper
		if r.handed, err = s.cfg.Store.ReportHandedAt(ctx, run.ID, run.ParentRunID); err != nil {
			return timedRead{}, err
		}
		switch {
		case s.cfg.HelperReleaseAfter <= 0:
			r.after = 0
		case !r.handed.IsZero():
			r.after = s.cfg.HelperReleaseAfter
		}
	}
	if sess := s.acp.session(e.runID); sess != nil {
		r.cards = len(sess.State().Pending)
	}
	return r, nil
}

// timedFactsLocked joins what r read with e's record. The caller holds
// s.mu.
func (s *Scheduler) timedFactsLocked(e *supervised, r timedRead) timedFacts {
	f := timedFacts{
		after:        r.after,
		base:         latest(cmp.Or(r.handed, e.timed.Finished), e.lastUsed, e.timed.Work),
		live:         e.status.Live(),
		interactive:  e.launchMode.Interactive(),
		spare:        e.spare != nil,
		personPaused: e.personPaused,
		activity:     e.activity,
		asleep:       !e.asleepSince.IsZero(),
		change:       e.releaseHoldLocked(),
		requests:     r.cards + len(e.pendingInputs) + len(e.sudo),
		conversation: r.resumes && e.conversationErr == "" && domain.ValidAgentSessionID(cmp.Or(e.agentSessionID, r.session)),
		isolated:     r.isolated,
		proof:        s.cfg.WorkProof != nil,
		returns:      s.cfg.ReturnProof != nil,
	}
	if e.timed.Finished.IsZero() {
		f.base = time.Time{}
	}
	switch {
	case e.diskAtSleep || e.diskHeld:
		f.latch = "the sandbox is at its disk limit, after which only a person's Resume starts the next one"
	case e.wakeErr != nil:
		f.latch = "the sandbox's last wake failed"
	}
	return f
}

// tryTimedRelease judges e's timed release, and starts it when all six
// conditions hold at this check; it reports whether it did. It stores the
// time the sandbox is due, and logs each change of that time and of what
// holds a sandbox past it: those lines and the release's own are the record
// a run over days is checked against.
func (s *Scheduler) tryTimedRelease(ctx context.Context, e *supervised, now time.Time) bool {
	read, err := s.readTimed(ctx, e)
	s.mu.Lock()
	if s.runs[e.runID] != e || e.gone || e.end != nil {
		s.mu.Unlock()
		return false
	}
	if err != nil {
		// What cannot be read holds.
		s.mu.Unlock()
		s.timedHeld(e, "the session could not be read: "+err.Error(), timedRecheck)
		return false
	}
	e.timedBase = latest(e.timed.Finished, e.lastUsed, e.timed.Work)
	due, hold := judgeTimed(s.timedFactsLocked(e, read), now)
	if !due.Equal(e.timed.Due) || read.rule != e.timed.Rule {
		if due.IsZero() {
			s.timedOffLocked(e)
		}
		e.timed.Due, e.timed.Rule, e.timedHold = due, read.rule, ""
		s.flushTimedLocked(e)
		if !due.IsZero() {
			s.logTimed("due", e.runID, read.rule, due)
		}
	}
	if due.IsZero() {
		// The rule is off for this session: it is read again in a while.
		e.timedCheck = now.Add(timedRecheck)
	}
	s.mu.Unlock()
	if due.IsZero() || now.Before(due) {
		return false
	}
	if hold == "" {
		if work := s.releaseHold(e); work != "" {
			hold = "F3: " + work
		}
	}
	if hold == "" {
		if refused := s.cfg.ReturnProof.ReturnWaits(ctx, e.runID); refused != nil {
			hold = "F6: " + refused.Error()
		}
	}
	if hold == "" && !e.lifecycleMu.TryLock() {
		return false
	}
	if hold != "" {
		s.timedHeld(e, hold, timedRecheck)
		return false
	}
	done, err := s.startRelease(e, "", func(intent *endIntent) error {
		still, hold := judgeTimed(s.timedFactsLocked(e, read), now)
		if !still.Equal(due) || hold != "" {
			return fmt.Errorf("%w: the session changed since its timed release was due: %s", ErrInvalidTransition, hold)
		}
		intent.Reason = timedFinishedReason
		if !read.handed.IsZero() {
			intent.Reason = timedHelperReason
		}
		intent.Timed = &timedIntent{Rule: read.rule, Due: due, Sandbox: sandboxInstance(e), Asleep: e.asleepSince}
		return nil
	})
	if done == nil {
		e.lifecycleMu.Unlock()
	}
	if err != nil {
		slog.Debug("scheduler: a timed release did not start", "run", e.runID, "error", err)
	}
	return done != nil
}

// timedHeld records that hold keeps e's sandbox past its time, logs it
// when it is news, and sets the next check wait from now.
func (s *Scheduler) timedHeld(e *supervised, hold string, wait time.Duration) {
	s.mu.Lock()
	news := e.timedHold != hold
	e.timedHold, e.timedCheck = hold, s.cfg.Now().Add(wait)
	rule, due := e.timed.Rule, e.timed.Due
	s.mu.Unlock()
	if news {
		s.logTimed("held", e.runID, rule, due, "reason", hold)
	}
}

// proveTimed is the last check of the timed release t of entry's sandbox
// cid, after its commit and publish and before anything is removed: the
// sandbox is the one the check saw and has not run since, nobody asked for
// a new one, the work was saved, and WorkProof proves it. It reports
// whether the release goes on. One that does not is taken back, the sandbox
// stays as it slept, and startAfter says a person waits for it.
func (s *Scheduler) proveTimed(ctx context.Context, entry *supervised, t timedIntent, cid runtime.ID, saved bool) (ok, startAfter bool) {
	// Proving every checkout may take minutes. Commit to removal under
	// the same lock that records a return, after rechecking the sandbox.
	check := func() string {
		switch {
		case entry.end.StartAfter:
			return "F3: a person used the session"
		case entry.containerID != cid || sandboxInstance(entry) != t.Sandbox || !entry.asleepSince.Equal(t.Asleep):
			return "F3: the sandbox ran since the check"
		case !saved:
			return "F5: the session's work could not be committed and published"
		case s.cfg.WorkProof == nil:
			return "F5: this server cannot prove that the work is saved"
		}
		return ""
	}
	s.mu.Lock()
	if s.runs[entry.runID] != entry || !entry.releasingLocked() {
		s.mu.Unlock()
		return false, false
	}
	hold := check()
	if hold == "" {
		proof := s.cfg.WorkProof
		s.mu.Unlock()
		err := proof.Prove(ctx, entry.runID, cid)
		s.mu.Lock()
		if s.runs[entry.runID] != entry || !entry.releasingLocked() {
			s.mu.Unlock()
			return false, false
		}
		if hold = check(); hold == "" {
			var need *needsPark
			if errors.As(err, &need) && s.images != nil && s.parks != nil && ctx.Err() == nil {
				next := *entry.end
				next.Park = &parkRequest{
					Generation: need.generation, At: s.cfg.Now().UTC(),
					Reason: publicRunStatusReason(gitengine.ReasonText(need.error)),
				}
				next.Step = protocol.SandboxStepRemove
				entry.end = &next
				if err = s.writeSidecar(entry.sidecar()); err == nil {
					err = fsyncDir(s.cfg.StateDir)
				}
			} else if err == nil {
				s.updateEndLocked(entry, func(i *endIntent) { i.Step = protocol.SandboxStepRemove })
			}
			if err == nil {
				s.mu.Unlock()
				s.publishSleep(entry)
				return true, false
			}
			hold = "F5: " + err.Error()
		}
	}
	startAfter = entry.end.StartAfter
	entry.end, entry.finalizing = nil, false
	entry.timed.Retry = s.cfg.Now().Add(timedRetry)
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		// The record still names the release: the next server runs this
		// check again.
		slog.Warn("scheduler: record that a timed release was taken back", "run", entry.runID, "error", err)
	}
	s.mu.Unlock()
	s.timedHeld(entry, hold, timedRetry)
	s.publishSleep(entry)
	return false, startAfter
}
