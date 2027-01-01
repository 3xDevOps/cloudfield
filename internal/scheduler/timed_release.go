package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
	timedRemoteHold = "F5: the sandbox is on another machine, and this server cannot prove that the work there is saved"
	timedFinished   = "finished"
	timedHelper     = "helper"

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

type timedWorker struct {
	Intent store.WorkerCaptureIntent `json:"intent"`
	At     time.Time                 `json:"at"`
}

// timedIntent marks a release as a timed one: the rule, the time it was
// due, and the sandbox, its sleep and the later of the session's last use
// and last work as the check saw them, which the release reads again
// before it removes anything.
type timedIntent struct {
	Worker  *timedWorker `json:"worker,omitempty"`
	Rule    string       `json:"rule"`
	Due     time.Time    `json:"due"`
	Sandbox string       `json:"sandbox"`
	Asleep  time.Time    `json:"asleep"`
	Base    time.Time    `json:"base,omitzero"`
}

// timedFacts are what one check of a timed release knows of a session.
type timedFacts struct {
	// after is the rule's time, zero when the rule is off, and base the
	// latest of the report or its reading, the last use and the last work.
	after time.Duration
	base  time.Time

	live, interactive, spare, personPaused bool
	activity                               domain.RunActivity
	// reported says a subsession made the outcome report its rule counts
	// from: its failure then counts as its success does.
	reported bool

	asleep  bool
	change  string
	request bool

	// goes says the only copy of the conversation goes with the sandbox.
	reopens, conversation, goes bool

	// remote says the sandbox is on another machine, whose saved work this
	// server has no proof of.
	proof, remote bool

	returns bool
	latch   string
}

// judgeTimed answers when the rule lets a finished session's sandbox go,
// zero for a session that is not finished or a rule that is off, and for
// one past that time what holds it: the first of the six conditions that
// fails, empty when all hold. A subsession whose report says it failed is
// finished with it; any other failed session is not.
func judgeTimed(f timedFacts, now time.Time) (due time.Time, hold string) {
	finished := f.activity == domain.ActivityFinished || f.reported && f.activity == domain.ActivityFailed
	if f.after <= 0 || !f.live || !finished || f.base.IsZero() {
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
	case f.request:
		hold = "F3: a request waits for a person"
	case !f.reopens:
		hold = "F4: the agent is not known to reopen its conversation in a new sandbox"
	case !f.conversation:
		hold = "F4: no recorded conversation the agent can reopen"
	case f.goes:
		hold = "F4: the only copy of the session's conversation goes with its sandbox"
	case !f.proof:
		hold = "F5: this server cannot prove that the work is saved"
	case f.remote:
		hold = timedRemoteHold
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

// NoteWork records that bytes crossed one of run's connections. They are a
// use of the session: no release takes a server someone reaches through a
// forwarded port.
func (s *Scheduler) NoteWork(run domain.RunID) { s.NoteUse(run) }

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
// or failed, which a subsession's report may count from, and stops it when
// it becomes anything else. The caller holds s.mu, before it sets the
// activity.
func (s *Scheduler) timedActivityLocked(e *supervised, to domain.RunActivity, now time.Time) {
	switch {
	case !s.timedOn():
	case !timedReported(to):
		s.timedOffLocked(e)
		e.timed, e.timedHold, e.timedCheck = timedClock{Work: e.timed.Work}, "", time.Time{}
	case e.activity != to || e.timed.Finished.IsZero():
		s.timedOffLocked(e)
		e.timed, e.timedHold, e.timedCheck = timedClock{Finished: now, Work: e.timed.Work}, "", time.Time{}
	}
}

// timedReported reports whether a is an activity a timed release may count
// from: judgeTimed says which sessions' failure does.
func timedReported(a domain.RunActivity) bool {
	return a == domain.ActivityFinished || a == domain.ActivityFailed
}

// seedTimed is the clock the record of r starts from: the one its file
// holds, which no restart moves. A finished session with no clock, which a
// server with no timed release left or one that stopped before its first
// pass, starts now. A sandbox that was awake when the last server stopped
// may have worked after its record was last written, which is at most pass,
// the time between two passes, before that stop: its last work reads as
// that late, and as now when the record does not say when it was written.
func seedTimed(on bool, r *domain.Run, sc sidecar, now time.Time, pass time.Duration) timedClock {
	if !on || !r.Status.Live() || !timedReported(r.Activity) {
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
// its time was never worked out, what it counts from moved since, the time
// has come, or the last check asked for another, as it does while what it
// read outside e's record may still move the time. The caller holds s.mu.
func (s *Scheduler) timedDueLocked(e *supervised, now time.Time) bool {
	c := e.timed
	if c.Finished.IsZero() || e.gone || e.containerID == "" || now.Before(c.Retry) || now.Before(e.timedCheck) {
		return false
	}
	return c.Due.IsZero() || !e.timedCheck.IsZero() || !e.timedBase.Equal(latest(c.Finished, e.lastUsed, c.Work)) || !now.Before(c.Due)
}

// timedRead is what a check of a timed release reads outside s.mu.
type timedRead struct {
	rule               string
	after              time.Duration
	handed, reportedAt time.Time
	session            string
	reopens            bool
	isolated           bool
	profile            harness.Profile
	remote             bool
	machine            string
	generation         int64
	single             bool
	card               bool
}

// readTimed reads e's row for the rule its sandbox is on. A subsession is
// on the helper rule, counted from when its parent's agent read its latest
// report, and one whose report was not read waits the finished time. The
// rule is off for one that was sent a message since that report: it has a
// new instruction.
func (s *Scheduler) readTimed(ctx context.Context, e *supervised) (timedRead, error) {
	run, err := s.cfg.Store.GetRun(ctx, e.runID)
	if err != nil {
		return timedRead{}, fmt.Errorf("read the session: %w", err)
	}
	r := timedRead{
		rule: timedFinished, after: s.cfg.FinishedReleaseAfter,
		session: run.HarnessSessionID, reopens: s.reopens(run.Harness), isolated: run.Permission == domain.PermissionIsolated,
		remote: elsewhere(run), machine: run.Machine, generation: run.VMGeneration, single: !run.Spare && len(run.Extras) == 0,
	}
	r.profile, _ = harness.Lookup(run.Harness)
	if run.Mode == domain.LaunchTUI {
		// A Standard session's agent comes back by its resume command.
		if r.profile, _, err = s.launchProfile(ctx, run.HomeMember(), run.AccountMember(), run.Harness); err != nil {
			return timedRead{}, fmt.Errorf("read the agent's resume command: %w", err)
		}
		r.reopens = len(r.profile.ResumeArgs) > 0
	}
	if run.OutcomeHeld() {
		r.rule = timedHelper
		delivery, err := s.cfg.Store.ReportDelivery(ctx, run.ID, run.ParentRunID)
		if err != nil {
			return timedRead{}, err
		}
		r.handed, r.reportedAt = delivery.HandedAt, delivery.ReportedAt
		switch {
		case s.cfg.HelperReleaseAfter <= 0 || delivery.FollowUp || r.reportedAt.IsZero():
			r.after = 0
		case !r.handed.IsZero():
			r.after = s.cfg.HelperReleaseAfter
			// Its parent has the result. An Enhanced agent is started
			// again on the conversation it recorded, or on a new one. One
			// whose conversation is known to go with the sandbox is held.
			r.reopens = r.reopens || run.Mode == domain.LaunchACP
		}
	}
	if sess := s.acp.session(e.runID); sess != nil {
		r.card = len(sess.State().Pending) > 0
	}
	return r, nil
}

// timedFactsLocked joins what r read with e's record. The caller holds
// s.mu.
func (s *Scheduler) timedFactsLocked(e *supervised, r timedRead) timedFacts {
	f := timedFacts{
		after:        r.after,
		base:         latest(cmp.Or(r.handed, r.reportedAt, e.timed.Finished), e.lastUsed, e.timed.Work),
		live:         e.status.Live(),
		interactive:  e.launchMode.Interactive(),
		spare:        e.spare != nil,
		personPaused: e.personPaused,
		activity:     e.activity,
		reported:     !r.reportedAt.IsZero(),
		asleep:       !e.asleepSince.IsZero(),
		change:       e.releaseHoldLocked(),
		request:      holdsCardLocked(e) || r.card || len(e.pendingInputs) > 0 || len(e.sudo) > 0,
		reopens:      r.reopens,
		conversation: e.conversationErr == "" && domain.ValidAgentSessionID(cmp.Or(e.agentSessionID, r.session)),
		goes:         r.isolated || onlyInSandbox(r.profile, e.confined.Confined, e.scoped),
		proof:        s.cfg.WorkProof != nil,
		remote:       r.remote,
		returns:      s.cfg.ReturnProof != nil,
	}
	if e.timed.Finished.IsZero() {
		f.base = time.Time{}
	}
	switch {
	case e.diskHeld:
		f.latch = "the server paused the session while it was low on disk"
	case e.wakeErr != nil:
		f.latch = "the sandbox's last wake failed"
	}
	return f
}

type workerTarget func(context.Context, domain.RunID) (store.WorkerCaptureIntent, error)

func (target workerTarget) deadline(ctx context.Context, run domain.RunID, read timedRead, now time.Time) (*timedWorker, error) {
	i, err := target(ctx, run)
	if err != nil {
		return nil, err
	}
	if i.Run != run || i.Worker == "" || i.Worker == store.WorkersNone || i.Worker != read.machine || i.Generation != read.generation || i.Wake == 0 {
		return nil, errors.New("the worker placement changed")
	}
	return &timedWorker{Intent: i, At: now.UTC()}, nil
}

// tryTimedRelease judges e's timed release, and starts it when all six
// conditions hold at this check; it reports whether it did. It stores the
// time the sandbox is due, and logs each change of that time and of what
// holds a sandbox past it: those lines and the release's own are the record
// a run over days is checked against.
func (s *Scheduler) tryTimedRelease(ctx context.Context, e *supervised, now time.Time) bool {
	read, err := s.readTimed(ctx, e)
	var target workerTarget
	if read.remote && read.single {
		target = s.timedCaptureTarget()
		read.remote = target == nil
	}
	s.mu.Lock()
	if s.runs[e.runID] != e || e.gone || e.end != nil {
		s.mu.Unlock()
		return false
	}
	if err != nil {
		// What cannot be read holds.
		s.mu.Unlock()
		s.timedHeld(e, "the session could not be read: "+err.Error(), timedRecheck, nil)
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
	e.timedCheck = time.Time{}
	if due.IsZero() || read.rule == timedHelper && read.handed.IsZero() && now.Before(due) {
		// The rule is off for this session, or its time moves when its
		// parent's agent reads its report: it is read again in a while.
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
	var worker *timedWorker
	if hold == "" && target != nil {
		worker, err = target.deadline(ctx, e.runID, read, now)
		if err != nil {
			hold = "F5: " + err.Error()
		}
	}
	if hold == "" && !e.lifecycleMu.TryLock() {
		return false
	}
	if hold != "" {
		s.timedHeld(e, hold, timedRecheck, nil)
		return false
	}
	var cid runtime.ID
	done, err := s.startRelease(e, "", func(intent *endIntent) error {
		cid = e.containerID
		still, hold := judgeTimed(s.timedFactsLocked(e, read), now)
		if !still.Equal(due) || hold != "" {
			return fmt.Errorf("%w: the session changed since its timed release was due: %s", ErrInvalidTransition, hold)
		}
		intent.Reason = timedFinishedReason
		if !read.handed.IsZero() {
			intent.Reason = timedHelperReason
		}
		intent.Timed = &timedIntent{Worker: worker, Rule: read.rule, Due: due, Sandbox: sandboxInstance(e), Asleep: e.asleepSince, Base: latest(e.lastUsed, e.timed.Work)}
		return nil
	})
	if done == nil {
		e.lifecycleMu.Unlock()
	}
	if err != nil {
		slog.Debug("scheduler: a timed release did not start", "run", e.runID, "error", err)
	}
	if done != nil {
		s.sweepAfter(e, cid, done)
	}
	return done != nil
}

// sweepAfter runs releaseIdle again once the timed release of e's sandbox
// cid, whose job closes done, removed it, so sandboxes that fell due
// together go one after another and not one a pass. A release that removed
// nothing starts no sweep: the next pass judges again.
func (s *Scheduler) sweepAfter(e *supervised, cid runtime.ID, done <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.superCtx.Err() != nil {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		select {
		case <-done:
		case <-s.superCtx.Done():
			return
		}
		s.mu.Lock()
		released := s.runs[e.runID] == e && e.end == nil && e.containerID != cid
		s.mu.Unlock()
		if released {
			s.releaseIdle(s.superCtx)
		}
	}()
}

// returnAfterRelease is ReturnWaits for a session whose release runs, which
// ReturnWaits refuses as ending: it answers nil only when a refused start
// of the sandbox that follows the release waits and is tried again.
func (s *Scheduler) returnAfterRelease(run domain.RunID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[run]; entry == nil || entry.status.Terminal() || !entry.releasingLocked() {
		return fmt.Errorf("%w: %s is not open with a release under way, so nothing starts a sandbox for it", ErrNoLiveEnvironment, run)
	}
	return nil
}

// returnStill asks ReturnProof again for a session whose release runs.
func (s *Scheduler) returnStill(ctx context.Context, run domain.RunID) error {
	proof := s.cfg.ReturnProof
	switch own, ok := proof.(*Scheduler); {
	case proof == nil:
		return errors.New("this server cannot tell that a refused start waits and is retried")
	case ok:
		return own.returnAfterRelease(run)
	}
	return proof.ReturnWaits(ctx, run)
}

// sampleTimedWork records as work the CPU that the VM of each session with
// a clock, awake and not frozen, asked for over the CPU watch's last
// minute: more than guestBusyPercent of one core, counting the time its
// vCPUs waited for the host. A VM the watch has no full reading of reads
// as busy. A runtime with no such counters is left to the sleep check's
// own reading.
func (s *Scheduler) sampleTimedWork(now time.Time) {
	if _, ok := s.cfg.Runtime.(cpuUseRuntime); !ok || !s.timedOn() {
		return
	}
	awake := make(map[*supervised]runtime.ID)
	s.mu.Lock()
	for _, e := range s.runs {
		if !e.timed.Finished.IsZero() && e.asleepSince.IsZero() && !e.paused && !e.gone && e.containerID != "" {
			awake[e] = e.containerID
		}
	}
	s.mu.Unlock()
	if len(awake) == 0 {
		return
	}
	busy := make(map[*supervised]bool, len(awake))
	s.vmCPU.mu.Lock()
	for e, id := range awake {
		busy[e] = cpuBusy(s.vmCPU.rings[id], now)
	}
	s.vmCPU.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	for e, id := range awake {
		if busy[e] && s.runs[e.runID] == e && e.containerID == id && e.asleepSince.IsZero() {
			s.noteWorkLocked(e, now)
		}
	}
}

// sampleSleepingWork is sampleTimedWork for e alone, whose VM is about to
// be marked asleep: no later pass samples a VM that sleeps, so the work of
// its last minute is recorded now.
func (s *Scheduler) sampleSleepingWork(e *supervised) {
	if _, ok := s.cfg.Runtime.(cpuUseRuntime); !ok || !s.timedOn() {
		return
	}
	s.mu.Lock()
	cid, timed := e.containerID, !e.timed.Finished.IsZero()
	s.mu.Unlock()
	if !timed {
		return
	}
	now := time.Now().UTC()
	s.vmCPU.mu.Lock()
	busy := cpuBusy(s.vmCPU.rings[cid], now)
	s.vmCPU.mu.Unlock()
	if busy {
		s.mu.Lock()
		s.noteWorkLocked(e, now)
		s.mu.Unlock()
	}
}

// cpuBusy reports whether ring, a VM's readings up to now, shows it asking
// for more than guestBusyPercent of one core: the CPU time it used and the
// longer of the time it waited for a CPU and the time its limit stopped
// it. Readings that are stale or span less than heldMinWindow say nothing,
// which reads as busy.
func cpuBusy(ring []cpuReading, now time.Time) bool {
	if len(ring) < 2 || now.Sub(ring[len(ring)-1].at) > vmCPUStale {
		return true
	}
	first, last := ring[0], ring[len(ring)-1]
	window := last.at.Sub(first.at)
	if window < heldMinWindow {
		return true
	}
	waited := float64(counterDelta(first.use.ThrottledUsec, last.use.ThrottledUsec))
	if a, b := first.use.PressureSomeUsec, last.use.PressureSomeUsec; a != nil && b != nil {
		waited = max(waited, *b-*a)
	}
	asked := float64(counterDelta(first.use.UsageUsec, last.use.UsageUsec)) + waited
	return asked*100 > guestBusyPercent*float64(window.Microseconds())
}

// timedHeld records that hold keeps e's sandbox past its time, logs it
// when it is news, and sets the next check wait from now.
func (s *Scheduler) timedHeld(e *supervised, hold string, wait time.Duration, intent *timedIntent) {
	s.mu.Lock()
	news := e.timedHold != hold
	e.timedHold, e.timedCheck = hold, s.cfg.Now().Add(wait)
	rule, due := e.timed.Rule, e.timed.Due
	s.mu.Unlock()
	if !news {
		return
	}
	// A restart with the timers off keeps only the release's intent.
	// Account for the missed deadline before retiring it.
	off := intent != nil && due.IsZero()
	if off {
		rule, due = intent.Rule, intent.Due
	}
	if due.IsZero() {
		slog.Warn("scheduler: timed release", "run", e.runID, "reason", hold)
		return
	}
	s.logTimed("held", e.runID, rule, due, "reason", hold)
	if off {
		s.logTimed("off", e.runID, rule, due)
	}
}

// proveTimed is the last check of the timed release t of entry's sandbox
// cid, after its commit and publish, or before the publish of captured
// work, and before anything is removed: the
// sandbox is the one the check saw and has not run since, nobody asked for
// a new one, the work was saved, and WorkProof proves it. It reports
// whether the release goes on. One that does not is taken back, the sandbox
// stays as it slept, and startAfter says a person waits for it. rescued,
// when set, is the park a rescue VM asked for in place of the work proof.
func (s *Scheduler) proveTimed(ctx context.Context, entry *supervised, t timedIntent, cid runtime.ID, saved bool, rescued *needsPark) (ok, startAfter bool) {
	// Proving every checkout may take minutes. Commit to removal under
	// the same lock that records a return, after rechecking the sandbox.
	check := func() string {
		switch {
		case entry.end.StartAfter:
			return "F3: a person used the session"
		case s.heldLocked(entry.runID) != nil:
			return "F3: a hold by the operator"
		case entry.containerID != cid || sandboxInstance(entry) != t.Sandbox || !entry.asleepSince.Equal(t.Asleep):
			return "F3: the sandbox ran since the check"
		case latest(entry.lastUsed, entry.timed.Work).After(t.Base):
			return "F2: the session was used or its sandbox worked since the check"
		case holdsCardLocked(entry) || len(entry.pendingInputs) > 0 || len(entry.sudo) > 0:
			return "F3: a request waits for a person"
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
	wait := timedRetry
	hold := check()
	if hold == "" {
		proof, captured := s.cfg.WorkProof, entry.end.Captured
		s.mu.Unlock()
		var err error
		switch {
		case captured != nil:
			err = s.proveCaptured(ctx, entry.runID, *captured)
		case rescued != nil:
			err = rescued
		default:
			err = proof.Prove(ctx, entry.runID, cid)
		}
		// The check that recorded this release asked before it, and a
		// restart or a change of the settings may lie between.
		returns := s.returnStill(ctx, entry.runID)
		// A restart can change either timer. A helper's report can
		// also be delivered or followed by a new instruction.
		read, readErr := s.readTimed(ctx, entry)
		working := s.agentAtWork(entry)
		s.mu.Lock()
		if s.runs[entry.runID] != entry || !entry.releasingLocked() {
			s.mu.Unlock()
			return false, false
		}
		facts := s.timedFactsLocked(entry, read)
		// This release holds the lifecycle lock and is itself the end
		// in progress. A clock correction may put the deadline ahead again.
		facts.change = ""
		now := s.cfg.Now()
		due, changed := judgeTimed(facts, now)
		var need *needsPark
		park := errors.As(err, &need) && s.images != nil && s.parks != nil && ctx.Err() == nil
		switch hold = check(); {
		case hold != "":
		case err != nil && !park:
			hold = "F5: " + err.Error()
		case readErr != nil:
			hold, wait = "the session could not be read: "+readErr.Error(), timedRecheck
			if t.Rule == timedHelper {
				hold = "F2: the helper report could not be checked: " + readErr.Error()
			}
		case read.rule != t.Rule || due.IsZero() || !due.Equal(t.Due) || now.Before(due):
			hold, wait = "F2: the session changed since its timed release was due", timedRecheck
			if t.Rule == timedHelper {
				hold = "F2: the helper's release time changed during the check"
			}
		case changed != "":
			hold, wait = changed, timedRecheck
		case working:
			hold, wait = "F3: the agent's work", timedRecheck
		case returns != nil:
			hold = "F6: " + returns.Error()
		default:
			change := func(i *endIntent) { i.Step = protocol.SandboxStepRemove }
			if park {
				req := need.request(s.cfg.Now())
				change = func(i *endIntent) { i.Park, i.Step = req, protocol.SandboxStepRemove }
			}
			// A park or a publish of captured work follows only a
			// removal on disk: neither is taken back.
			if park || captured != nil {
				if err = s.persistEndLocked(entry, change); err != nil {
					hold = "F5: " + err.Error()
					break
				}
			} else {
				s.updateEndLocked(entry, change)
			}
			s.mu.Unlock()
			s.publishSleep(entry)
			return true, false
		}
	}
	startAfter = entry.end.StartAfter
	entry.end, entry.finalizing = nil, false
	entry.timed.Retry = s.cfg.Now().Add(wait)
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		// The record still names the release: the next server runs this
		// check again.
		slog.Warn("scheduler: record that a timed release was taken back", "run", entry.runID, "error", err)
	}
	s.mu.Unlock()
	s.timedHeld(entry, hold, wait, &t)
	s.publishSleep(entry)
	return false, startAfter
}
