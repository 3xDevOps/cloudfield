package watch

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	// waitRunPoll reads a run target again when no event arrived, so a
	// deleted run is noticed.
	waitRunPoll = 10 * time.Minute
	// waitTerminalPoll reads a terminal target again when no exit was
	// announced, as after a restart, and waitTerminalBound bounds one read,
	// which can wait for a sandbox that does not answer.
	waitTerminalPoll  = time.Minute
	waitTerminalBound = 10 * time.Second
	// registeredRetention keeps the conditions of a report not yet applied
	// for its retry.
	registeredRetention = 24 * time.Hour
)

// RunNotifier writes a server-authored message into a run's inbox and
// wakes the run. A retry with the same key adds nothing and reports it
// written; written is false for a run that ended. Satisfied by
// *coord.Service.
type RunNotifier interface {
	NotifyRun(ctx context.Context, from, to, source domain.RunID, body, correlation, key string) (written bool, err error)
	// NotifyWait is NotifyRun from the run of d's wait to itself, correlated
	// with that wait. It records d with the message, or fails
	// store.ErrWaitClaimLost once the wait changed.
	NotifyWait(ctx context.Context, d *store.WaitDelivery, source domain.RunID, body, key string) (written bool, err error)
}

// Terminals reads the terminals runs wait on. Satisfied by
// *scheduler.Scheduler.
type Terminals interface {
	// WaitTerminal is run's terminal name, or store.ErrNotFound. It never
	// wakes the run.
	WaitTerminal(ctx context.Context, run domain.RunID, name string) (protocol.WaitTerminal, error)
}

// UseTerminals enables the terminal conditions of waits. Call it before
// Start.
func (s *Service) UseTerminals(t Terminals) { s.terminals = t }

// TerminalExited has the background read run's terminal conditions now: a
// command of one of its terminals exited. It does not block.
func (s *Service) TerminalExited(run domain.RunID) {
	s.mu.Lock()
	s.exited[run] = true
	s.mu.Unlock()
	s.wake()
}

// readExited reads the terminal conditions of the runs TerminalExited named.
func (s *Service) readExited(ctx context.Context) {
	s.mu.Lock()
	runs := slices.Collect(maps.Keys(s.exited))
	clear(s.exited)
	s.mu.Unlock()
	if len(runs) == 0 {
		return
	}
	byRun, err := s.store.RunWaitConditionsOf(ctx, runs)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("watch: list the waits on terminals that exited; their next poll reads them", "error", err)
		}
		return
	}
	for _, waits := range byRun {
		for _, w := range waits {
			if w.Kind != protocol.WaitKindTerminalExited {
				continue
			}
			s.readAside(ctx, w.ID, readNow)
		}
	}
}

// readAside reads wait id, on a terminal, apart from the loops every watch
// shares: a sandbox that does not answer would hold them up. One read of a
// wait runs at a time, and a readNow that finds one running has it read
// again. Called from a goroutine s.wg counts.
func (s *Service) readAside(ctx context.Context, id string, why waitRead) {
	s.mu.Lock()
	again, running := s.aside[id]
	s.aside[id] = running && (again || why == readNow)
	s.mu.Unlock()
	if running {
		return
	}
	s.wg.Go(func() {
		for {
			if err := s.evaluateWait(ctx, id, why); err != nil && ctx.Err() == nil {
				slog.Warn("watch: read a wait on a terminal; its next poll reads it", "wait", id, "error", err)
			}
			s.mu.Lock()
			if !s.aside[id] || ctx.Err() != nil {
				delete(s.aside, id)
				s.mu.Unlock()
				return
			}
			s.aside[id], why = false, readNow
			s.mu.Unlock()
		}
	})
}

// UseRunNotifier delivers the wakes of runs' waits. Call it before Start.
func (s *Service) UseRunNotifier(n RunNotifier) { s.notifier = n }

// RegisterWait records owner's waiting report with its conditions in one
// transaction. They stay registered, read by nothing, until the report is
// applied; store.MarkCoordStateReportApplied then arms them in place of
// the conditions the run waited on, due at once, so the next pass or a
// restart reads them even when SettleRunWaits does not finish. inserted
// is false for a retry of a recorded report, which registers nothing
// again.
func (s *Service) RegisterWait(ctx context.Context, owner *domain.Run, report *store.CoordStateReport, specs []protocol.WaitSpec) (bool, error) {
	// A retry is answered from its receipt, whatever became of its targets.
	if _, err := s.store.GetCoordStateReport(ctx, owner.ID, report.IdempotencyKey); err == nil {
		return s.store.RecordWaitingReport(ctx, report, nil)
	} else if !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	now := s.now()
	waits := make([]*store.RunWait, 0, len(specs))
	for _, spec := range specs {
		due, err := spec.Due(now)
		if err != nil {
			return false, invalid("%v", err)
		}
		w := &store.RunWait{
			Watch: store.Watch{
				MemberID: owner.MemberID, WorkspaceID: owner.WorkspaceID, Repo: spec.Repo, Number: spec.Number,
				TargetTitle: spec.Spec, Conditions: []string{spec.Kind}, Source: protocol.WatchSourceAgent,
				CreatedAt: now, UpdatedAt: now, ExpiresAt: due, NextCheckAt: &now,
			},
			Spec: spec.Spec, Kind: spec.Kind, TargetRun: domain.RunID(spec.RunID), HeadSHA: spec.HeadSHA,
		}
		if err = s.mayWaitOn(ctx, owner, w); err != nil {
			return false, err
		}
		if spec.CheckBack {
			w.Label = checkBackLabel
		}
		w.TargetKind = protocol.WatchTargetRun
		switch spec.Kind {
		case protocol.WaitKindRunFinished:
			err = s.waitTargetVisible(ctx, owner, w)
		case protocol.WaitKindRunReported:
			if err = s.waitTargetVisible(ctx, owner, w); err == nil {
				var last time.Time
				last, err = s.store.LastReportAt(ctx, w.TargetRun)
				w.Observation = last.Format(time.RFC3339Nano)
			}
		case protocol.WaitKindTime:
		case protocol.WaitKindTerminalExited:
			w.Observation, err = s.pinTerminal(ctx, owner.ID, spec)
		default:
			w.TargetKind = protocol.WatchTargetPR
			if _, ok := s.pr.(prSnapshots); !ok {
				return false, invalid("until %q: this server does not read pull requests", spec.Spec)
			}
		}
		if err != nil {
			return false, err
		}
		waits = append(waits, w)
	}
	if report.CreatedAt.IsZero() {
		report.CreatedAt = now
	}
	inserted, err := s.store.RecordWaitingReport(ctx, report, waits)
	if errors.Is(err, store.ErrRunWaitLimit) {
		return false, invalid("until: %s", strings.TrimPrefix(err.Error(), "store: "))
	}
	return inserted, err
}

// SettleBound is how long SettleRunWaits reads conditions before it
// leaves the rest to the background. A wake the background finds within
// SettleBound of the condition's registration, before the report read it,
// is held until then, so the report returns it instead.
const SettleBound = 10 * time.Second

const returnedInReport = "Returned in the report that registered it"

// SettleRunWaits reads run's armed pending conditions as they stand, for
// at most SettleBound, and returns the ones resolved whose wake it takes:
// the report that registered them returns those to the agent, so their
// wake is recorded delivered there and never sent to the inbox. A wake an
// inbox delivery already started on is left to it. A read cut short is
// left due for the background.
func (s *Service) SettleRunWaits(ctx context.Context, run domain.RunID) ([]protocol.WaitCondition, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), SettleBound)
	defer cancel()
	waits, err := s.store.RunWaitConditions(ctx, run)
	if err != nil {
		return nil, err
	}
	for _, w := range waits {
		if w.WaitState != protocol.WaitPending {
			continue
		}
		if err = s.evaluateWait(ctx, w.ID, readInReport); err != nil {
			if ctx.Err() != nil {
				s.wake()
				break
			}
			slog.Warn("watch: read a new wait; the background reads it", "wait", w.ID, "error", err)
		}
	}
	ctx = context.WithoutCancel(ctx)
	if waits, err = s.store.RunWaitConditions(ctx, run); err != nil {
		return nil, err
	}
	var out []protocol.WaitCondition
	for _, w := range waits {
		// Readers learn the report's conditions once they are armed and
		// read, however they stand.
		s.waitChanged(ctx, w)
		if !w.Woke() {
			continue
		}
		// A background read can resolve it first: its wake is taken back
		// unless a delivery attempt started, which counts before it writes.
		if w.DeliveryNextAt != nil && w.DeliveryAttempts == 0 {
			now := s.now()
			w.DeliveredAt, w.DeliveryNextAt = &now, nil
			d := store.WatchDelivery{Channel: protocol.WatchChannelRunInbox, Status: protocol.WatchStatusDelivered, Detail: returnedInReport, At: now}
			if err = s.store.SetRunWaitDelivery(ctx, w, d); errors.Is(err, store.ErrConflict) {
				if w, err = s.store.GetRunWait(ctx, w.ID); err != nil {
					return nil, err
				}
			} else if err != nil {
				return nil, err
			}
		}
		if w.DeliveredAt == nil || w.DeliveryAttempts > 0 {
			continue
		}
		p, err := waitProto(w)
		if err != nil {
			return nil, err
		}
		source, err := s.waitSource(ctx, w)
		if err != nil {
			// Whose text it is decides who reads it.
			slog.Warn("watch: leave out a resolved wait's detail", "wait", w.ID, "error", err)
			p.Detail = ""
		}
		p.SourceRunID = string(source)
		out = append(out, p)
	}
	return out, nil
}

// mayWaitOn refuses a carried or confined owner the conditions that read a
// commit or another session's report, whatever they name.
func (s *Service) mayWaitOn(ctx context.Context, owner *domain.Run, w *store.RunWait) error {
	if w.Kind != protocol.WaitKindCommitChecks && w.Kind != protocol.WaitKindRunReported {
		return nil
	}
	writer, err := s.store.WroteCarried(ctx, owner.ID)
	if err != nil {
		return err
	}
	if writer != "" {
		return invalid("until %q: this session cannot wait on that here", w.Spec)
	}
	return nil
}

// waitTargetVisible refuses w's target run when owner may not wait on it, in
// the same words when it does not exist and when owner's member cannot view
// it.
func (s *Service) waitTargetVisible(ctx context.Context, owner *domain.Run, w *store.RunWait) error {
	if w.TargetRun == owner.ID {
		return invalid("until %s: a run cannot wait for itself", w.Spec)
	}
	run, err := s.store.GetRun(ctx, w.TargetRun)
	if errors.Is(err, store.ErrNotFound) || err == nil && run.WorkspaceID != owner.WorkspaceID {
		return invalid("until %s: no such run", w.Spec)
	}
	if err != nil {
		return err
	}
	m, err := s.store.GetMember(ctx, owner.MemberID)
	if err != nil {
		return err
	}
	err = permissions.Check(permissions.View, permissions.ActorOf(m), permissions.Target{Workspace: run.WorkspaceID, Extra: run.ExtraWorkspaces()})
	if errors.Is(err, permissions.ErrNoAccess) {
		return invalid("until %s: no such run", w.Spec)
	}
	if err != nil {
		return invalid("until %s: %v", w.Spec, err)
	}
	return nil
}

// pinTerminal is the incarnation of run's terminal spec names, which a
// later terminal of the same name does not have.
func (s *Service) pinTerminal(ctx context.Context, run domain.RunID, spec protocol.WaitSpec) (string, error) {
	if s.terminals == nil {
		return "", invalid("until %q: this server keeps no terminals", spec.Spec)
	}
	ctx, cancel := context.WithTimeout(ctx, waitTerminalBound)
	defer cancel()
	t, err := s.terminals.WaitTerminal(ctx, run, spec.Terminal)
	if errors.Is(err, store.ErrNotFound) {
		return "", invalid("until %q: this session has no such terminal", spec.Spec)
	}
	if err != nil {
		return "", fmt.Errorf("read terminal %s: %w", spec.Terminal, err)
	}
	return t.Incarnation, nil
}

// waitReading is what one read of a wait's target found. done resolves
// the wait in state with outcome. summary is server-written; detail is
// third-party text. observation keys what it resolved on, so the same
// observation never wakes the run twice. head is the head commit a checks
// condition is bound to after the read.
type waitReading struct {
	done        bool
	state       string
	outcome     string
	summary     string
	detail      string
	observation string
	head        string
	link        string
	observed    protocol.WaitObserved
	next        time.Time
}

// errWaitUnreadable marks a target the wait can never read, which
// resolves it in the error state.
var errWaitUnreadable = errors.New("unreadable")

// waitRead is why a wait is read.
type waitRead int

const (
	// readDue leaves a wait that is not due.
	readDue waitRead = iota
	// readNow reads it whether due or not.
	readNow
	// readInReport is the read of the report that registered it, which
	// returns a resolution to the agent itself and reads GitHub afresh.
	readInReport
)

// evaluateWait reads wait id unless why leaves it: a pull request wait in
// backoff or between polls is left to its next check, as events about the
// owner run say nothing about it. A run target is read on its every event.
func (s *Service) evaluateWait(ctx context.Context, id string, why waitRead) error {
	for range 4 {
		w, err := s.store.GetRunWait(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if w.WaitState != protocol.WaitPending {
			return nil
		}
		err = s.commitWait(ctx, w, why)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return err
	}
	return fmt.Errorf("wait %s: changed by every concurrent evaluation", id)
}

func (s *Service) commitWait(ctx context.Context, w *store.RunWait, why waitRead) error {
	now, inline := s.now(), why == readInReport
	owner, err := s.store.GetRun(ctx, w.OwnerRunID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if owner.Status.Terminal() {
		return s.endWaits(ctx, w.OwnerRunID, "", "the run ended "+string(owner.Status), "", time.Time{})
	}
	// A time condition resolves at its deadline.
	expired := !w.ExpiresAt.After(now) && w.Kind != protocol.WaitKindTime
	notDue := w.NextCheckAt != nil && now.Before(*w.NextCheckAt)
	if why == readDue && !expired && notDue && w.TargetRun == "" {
		return nil
	}
	// A retried report does not read again what was read moments ago, nor
	// what failed and has a retry of its own to come.
	if inline && w.LastCheckAt != nil && (now.Sub(*w.LastCheckAt) < prReuse || w.Failures > 0 && notDue) {
		return nil
	}
	if err = s.allowed(ctx, &w.Watch); errors.Is(err, errRevoked) {
		return s.endWaits(ctx, w.OwnerRunID, "", "the run's member lost access: "+err.Error(), "", time.Time{})
	} else if err != nil {
		return err
	}
	before := *w
	w.LastCheckAt, w.UpdatedAt = &now, now
	first := inline || w.SourceCheckedAt == nil
	r, readErr := s.readWait(ctx, w, owner, now, first || expired, first)
	if readErr != nil && ctx.Err() != nil {
		if r.head == "" || r.head == before.HeadSHA {
			return ctx.Err()
		}
		// The commit a branch named at the first read stays the wait's.
		before.HeadSHA = r.head
		return cmp.Or(s.store.CommitRunWait(context.WithoutCancel(ctx), &before, nil), ctx.Err())
	}
	if r.head != "" {
		w.HeadSHA = r.head
	}
	// At its deadline the run is told what the read found, or, when it
	// failed, what the last one did.
	unread := expired && readErr != nil && !errors.Is(readErr, errWaitUnreadable)
	switch {
	case unread:
		w.Error, w.ErrorAt = readErr.Error(), &now
		r = waitReading{summary: strings.TrimPrefix(w.Summary+"; it cannot be read now", "; "), detail: w.Detail, link: r.link}
		readErr = nil
	case expired && readErr == nil && r.done:
		expired = false
	}
	if expired && readErr == nil {
		r.done, r.state, r.outcome, r.observation = true, protocol.WaitExpired, "expired", "expired"
	}
	if readErr != nil && !errors.Is(readErr, errWaitUnreadable) {
		w.Failures++
		w.Error, w.ErrorAt, w.State = readErr.Error(), &now, protocol.WatchError
		next := now.Add(backoff(w.Failures))
		var hint interface{ RetryAt() time.Time }
		if errors.As(readErr, &hint) && hint.RetryAt().After(next) {
			next = hint.RetryAt()
		}
		next = minTime(next, w.ExpiresAt)
		w.NextCheckAt = &next
		if err = s.store.CommitRunWait(ctx, w, nil); err == nil && waitMoved(&before, w) {
			s.waitChanged(ctx, w)
		}
		return err
	}
	if readErr != nil {
		r = waitReading{done: true, state: protocol.WaitError, outcome: "unreadable", observation: "unreadable",
			summary: "Cloudfield cannot read the target", detail: strings.TrimPrefix(readErr.Error(), errWaitUnreadable.Error()+": "),
			observed: r.observed, link: r.link}
		w.Error, w.ErrorAt = readErr.Error(), &now
	} else if !unread {
		w.SourceCheckedAt = &now
		w.Error = ""
	}
	if !unread {
		observed, marshalErr := json.Marshal(r.observed)
		if marshalErr != nil {
			return marshalErr
		}
		w.Observed, w.Detail, w.Failures = observed, r.detail, 0
	}
	w.Summary, w.Observation = r.summary, r.observation
	var n *store.WatchNotification
	if r.done {
		w.WaitState, w.Outcome, w.ResolvedAt = r.state, r.outcome, &now
		w.State, w.EndedAt, w.NextCheckAt = protocol.WatchDone, &now, nil
		if r.state == protocol.WaitExpired {
			w.State = protocol.WatchExpired
		}
		d := store.WatchDelivery{Channel: protocol.WatchChannelRunInbox, Status: protocol.WatchStatusPending, Detail: "Waking the run", At: now}
		switch {
		case inline:
			w.DeliveredAt = &now
			d.Status, d.Detail = protocol.WatchStatusDelivered, returnedInReport
		case before.LastCheckAt == nil && now.Before(w.CreatedAt.Add(SettleBound)):
			held := w.CreatedAt.Add(SettleBound)
			w.DeliveryNextAt = &held
		default:
			w.DeliveryNextAt = &now
		}
		n = &store.WatchNotification{
			Condition: w.Kind, Key: w.Outcome, Title: w.Spec, Body: waitBody(w, r.link, nil), Link: cmp.Or(r.link, RunLink(w.OwnerRunID)),
			CreatedAt: now, PushState: store.WatchPushNone, Deliveries: []store.WatchDelivery{d},
		}
	} else {
		w.State = protocol.WatchActive
		next := minTime(r.next, w.ExpiresAt)
		w.NextCheckAt = &next
	}
	if err = s.store.CommitRunWait(ctx, w, n); err != nil {
		return err
	}
	if waitMoved(&before, w) {
		s.waitChanged(ctx, w)
	}
	if w.DeliveryNextAt != nil {
		s.wake()
	}
	return nil
}

// waitMoved reports a change a reader of the wait shows: not a read that
// found the target as it was, which only moves the check times the
// scheduler reads on its own sweeps.
func waitMoved(before, after *store.RunWait) bool {
	return before.WaitState != after.WaitState || before.Summary != after.Summary || before.Detail != after.Detail ||
		before.Error != after.Error || before.Failures != after.Failures || before.HeadSHA != after.HeadSHA ||
		observedShown(before.Observed) != observedShown(after.Observed) || (before.DeliveryNextAt == nil) != (after.DeliveryNextAt == nil) ||
		(before.DeliveredAt == nil) != (after.DeliveredAt == nil)
}

// observedShown is an observation without when its merge queue was last
// read, which is a check time like the others. One that does not decode is
// compared as it is.
func observedShown(observed json.RawMessage) string {
	var o protocol.WaitObserved
	if json.Unmarshal(observed, &o) != nil {
		return string(observed)
	}
	o.QueueCheckedAt = ""
	shown, err := json.Marshal(o)
	if err != nil {
		return string(observed)
	}
	return string(shown)
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// readWait reads w's target. fresh asks GitHub rather than reuse a read
// made moments ago, and first takes a refusal as final (waitReadError).
func (s *Service) readWait(ctx context.Context, w *store.RunWait, owner *domain.Run, now time.Time, fresh, first bool) (waitReading, error) {
	if err := s.mayWaitOn(ctx, owner, w); errors.Is(err, ErrInvalid) {
		return waitReading{}, fmt.Errorf("%w: this session cannot wait on that here", errWaitUnreadable)
	} else if err != nil {
		return waitReading{}, fmt.Errorf("read how session %s runs: %w", owner.ID, err)
	}
	if w.TargetRun != "" {
		if err := s.waitTargetVisible(ctx, owner, w); errors.Is(err, ErrInvalid) {
			return waitReading{}, fmt.Errorf("%w: no such run", errWaitUnreadable)
		} else if err != nil {
			return waitReading{}, fmt.Errorf("read run %s: %w", w.TargetRun, err)
		}
	}
	switch w.Kind {
	case protocol.WaitKindRunFinished:
		return s.readWaitRun(ctx, w, now)
	case protocol.WaitKindRunReported:
		return s.readWaitReport(ctx, w, now)
	case protocol.WaitKindTerminalExited:
		return s.readWaitTerminal(ctx, w, now)
	case protocol.WaitKindTime:
		return readWaitTime(w, now), nil
	case protocol.WaitKindCommitChecks:
		return s.readWaitCommit(ctx, w, owner.HomeMember(), now, fresh, first)
	}
	return s.readWaitPR(ctx, w, owner.HomeMember(), now, fresh, first)
}

func (s *Service) readWaitRun(ctx context.Context, w *store.RunWait, now time.Time) (waitReading, error) {
	r := waitReading{link: RunLink(w.TargetRun), next: now.Add(jitter(waitRunPoll))}
	run, err := s.store.GetRun(ctx, w.TargetRun)
	if errors.Is(err, store.ErrNotFound) {
		return r, fmt.Errorf("%w: run %s no longer exists", errWaitUnreadable, w.TargetRun)
	}
	if err != nil {
		return r, fmt.Errorf("read run %s: %w", w.TargetRun, err)
	}
	r.observed.RunStatus = string(run.Status)
	outcome, ended := runEnd(run)
	if !ended {
		r.summary = "run " + string(run.ID) + " is " + string(run.Status)
		if run.Activity != "" {
			r.summary += ", " + string(run.Activity)
		}
		return r, nil
	}
	r.done, r.state, r.outcome = true, protocol.WaitResolved, outcome
	r.summary = "run " + string(run.ID) + " ended " + outcome
	if run.Status == domain.RunMerged {
		r.summary = "run " + string(run.ID) + " was closed as " + outcome
		var m *domain.Member
		actor, err := s.store.RunStatusActor(ctx, run.ID, run.Status)
		if err == nil && actor != "" {
			m, err = s.store.GetMember(ctx, actor)
		}
		switch {
		case err == nil && m != nil && permissions.ActorOf(m).Reaches(run.WorkspaceID):
			r.summary += " by " + quoteUntrusted(m.DisplayName)
		case err == nil && m != nil, actor != "" && errors.Is(err, store.ErrNotFound):
			r.summary += " by a former member"
		case err != nil && !errors.Is(err, store.ErrNotFound):
			slog.Warn("watch: read who closed a run; its wait resolves without the name", "run", run.ID, "error", err)
		}
	}
	r.detail = run.Reason
	r.observation = outcome
	if run.StatusChangedAt != nil {
		r.observation += "@" + strconv.FormatInt(run.StatusChangedAt.UnixNano(), 10)
	}
	return r, nil
}

// checkBackLabel is the label of a protocol.CheckBackSpec wait.
const checkBackLabel = "check-back"

func readWaitTime(w *store.RunWait, now time.Time) waitReading {
	due := w.ExpiresAt.UTC().Format("15:04:05Z on 2006-01-02")
	r := waitReading{next: w.ExpiresAt, summary: "due at " + due}
	if w.Label == checkBackLabel {
		r.summary = "check-back Cloudfield set while you wait on subsessions, " + r.summary
	}
	if !now.Before(w.ExpiresAt) {
		r.summary = "the time set was " + due
		r.done, r.state, r.outcome, r.observation = true, protocol.WaitResolved, "reached", "reached"
	}
	return r
}

// readWaitTerminal reads a terminal_exited wait against the incarnation its
// report pinned, which stays its observation while it is pending.
func (s *Service) readWaitTerminal(ctx context.Context, w *store.RunWait, now time.Time) (waitReading, error) {
	r := waitReading{link: RunLink(w.OwnerRunID), next: now.Add(jitter(waitTerminalPoll)), observation: w.Observation}
	if s.terminals == nil {
		return r, fmt.Errorf("%w: exit status unavailable: this server keeps no terminals", errWaitUnreadable)
	}
	spec, err := protocol.ParseWaitSpec(w.Spec)
	if err != nil {
		return r, fmt.Errorf("%w: %w", errWaitUnreadable, err)
	}
	ctx, cancel := context.WithTimeout(ctx, waitTerminalBound)
	defer cancel()
	t, err := s.terminals.WaitTerminal(ctx, w.OwnerRunID, spec.Terminal)
	if errors.Is(err, store.ErrNotFound) {
		return r, fmt.Errorf("%w: exit status unavailable: the terminal's record is gone", errWaitUnreadable)
	}
	if err != nil {
		return r, fmt.Errorf("read terminal %s: %w", spec.Terminal, err)
	}
	name := "terminal " + spec.Terminal
	if t.Incarnation != w.Observation {
		r.done, r.state, r.outcome = true, protocol.WaitResolved, "superseded"
		r.summary = name + " was replaced by a newer terminal of that name; the exit status of the one waited on is unavailable"
		last := lastObserved(w)
		r.observed.Command, r.observed.StartedAt = last.Command, last.StartedAt
		return r, nil
	}
	r.observed.Command, r.observed.StartedAt = cmp.Or(t.Command, spec.Terminal), stamp(&t.StartedAt)
	switch p := t.Process; {
	case p.ExitCode != nil:
		r.done, r.state, r.outcome, r.observed.ExitCode = true, protocol.WaitResolved, "exited", p.ExitCode
		r.summary = fmt.Sprintf("the command in %s %s with exit status %d", name, p.State, *p.ExitCode)
		if p.State == "stopped" {
			r.summary = fmt.Sprintf("the command in %s was stopped, exit status %d", name, *p.ExitCode)
		}
	case p.State == "exited":
		return r, fmt.Errorf("%w: exit status unavailable: %s", errWaitUnreadable, p.Reason)
	case t.Held:
		r.summary = name + " is held while the session is paused or asleep"
	case p.State != "running":
		return r, fmt.Errorf("read terminal %s: %s", spec.Terminal, p.Reason)
	default:
		r.summary = "the command in " + name + " is running"
	}
	return r, nil
}

// reportedOutcome starts the outcome of a run_reported wait its target's
// report resolved, before that report's own outcome.
const reportedOutcome = "reported-"

// readWaitReport reads a run_reported wait: its target's first report that
// took effect after the time its observation holds, or its end.
func (s *Service) readWaitReport(ctx context.Context, w *store.RunWait, now time.Time) (waitReading, error) {
	r := waitReading{link: RunLink(w.TargetRun), next: now.Add(jitter(waitRunPoll)), observation: w.Observation}
	since, err := time.Parse(time.RFC3339Nano, w.Observation)
	if err != nil {
		return r, fmt.Errorf("%w: the wait's last report was not kept: %w", errWaitUnreadable, err)
	}
	report, err := s.store.NextReport(ctx, w.TargetRun, since)
	if errors.Is(err, store.ErrNotFound) {
		ended, readErr := s.readWaitRun(ctx, w, now)
		// A live session that reported before the wait began is still to
		// report again.
		if readErr != nil || ended.done && domain.RunStatus(ended.observed.RunStatus).Terminal() {
			return ended, readErr
		}
		r.observed = ended.observed
		r.summary = "run " + string(w.TargetRun) + " is " + ended.observed.RunStatus + " and has not reported since the wait began"
		return r, nil
	}
	if err != nil {
		return r, fmt.Errorf("read the reports of run %s: %w", w.TargetRun, err)
	}
	r.done, r.state, r.outcome = true, protocol.WaitResolved, reportedOutcome+report.Outcome
	r.summary = "run " + string(w.TargetRun) + " reported " + report.Outcome
	r.detail = report.Summary
	if runes := []rune(r.detail); len(runes) > maxUntrusted {
		r.detail = string(runes[:maxUntrusted]) + "…"
	}
	return r, nil
}

// runEnd is how a run ended, in the outcomes run:<id>:finished resolves
// with; ended is false while it has not.
func runEnd(run *domain.Run) (outcome string, ended bool) {
	switch run.Status {
	case domain.RunMerged, domain.RunAbandoned, domain.RunFailed, domain.RunInterrupted:
		return string(run.Status), true
	case domain.RunCompleted:
		if run.Reason == domain.ReportedSuccessReason {
			return "reported-success", true
		}
		return "completed", true
	}
	if run.Status.Live() && run.Activity == domain.ActivityFinished {
		return "reported-success", true
	}
	if run.Status.Live() && run.Activity == domain.ActivityFailed && strings.HasPrefix(run.Reason, domain.ReportedFailureReason) {
		return "reported-failure", true
	}
	return "", false
}

// endWaits cancels run's pending waits registered before before, or all
// when it is zero, or only wait, and announces them.
func (s *Service) endWaits(ctx context.Context, run domain.RunID, wait, cause string, by domain.MemberID, before time.Time) error {
	ended, err := s.store.EndRunWaits(ctx, run, wait, protocol.WaitCancelled, cause, by, before, s.now())
	if err != nil {
		return err
	}
	for _, w := range ended {
		s.waitChanged(ctx, w)
	}
	return nil
}

// EndRunWaits cancels run's pending wait conditions registered before
// before, and their undelivered wakes, for cause, a relaunch. Conditions
// the agent registered after that moment stay.
func (s *Service) EndRunWaits(ctx context.Context, run domain.RunID, cause string, before time.Time) error {
	return s.endWaits(ctx, run, "", cause, "", before)
}

// WaitsChanged tells readers of run to read its waits again.
func (s *Service) WaitsChanged(ctx context.Context, run domain.RunID) {
	waits, err := s.store.RunWaitConditions(ctx, run)
	if err != nil {
		slog.Warn("watch: read the waits a report ended; their readers are not told", "run", run, "error", err)
	}
	for _, w := range waits {
		s.waitChanged(ctx, w)
	}
}

// HeldWaits names run's pending wait conditions on one line, each with what
// it was last seen as and its deadline, or is empty.
func (s *Service) HeldWaits(ctx context.Context, run domain.RunID) (string, error) {
	held, err := s.heldWaits(ctx, run)
	if err != nil {
		return "", err
	}
	texts := make([]string, 0, len(held))
	for _, w := range held {
		texts = append(texts, w.Spec+" ("+strings.Join(strings.Fields(heldState(w)), " ")+")")
	}
	return strings.Join(texts, ", "), nil
}

func (s *Service) heldWaits(ctx context.Context, run domain.RunID) ([]*store.RunWait, error) {
	waits, err := s.store.RunWaitConditions(ctx, run)
	return slices.DeleteFunc(waits, func(w *store.RunWait) bool { return w.WaitState != protocol.WaitPending }), err
}

// PromptAccepted is told that run's agent took a person's prompt, which
// starts its count of re-set timers over.
func (s *Service) PromptAccepted(ctx context.Context, run domain.RunID) error {
	return s.store.ClearTimers(ctx, run)
}

// HeldLine tells run's agent, beside a person's prompt, which waits the
// prompt leaves held; "" for none.
func (s *Service) HeldLine(ctx context.Context, run domain.RunID) (string, error) {
	held, err := s.HeldWaits(ctx, run)
	if err != nil || held == "" {
		return "", err
	}
	return "Cloudfield: you still wait on " + held + ". This message ends none of them: each stays until it fires, or until you report with --drop-waits (drop_waits).", nil
}

// CancelRunWait cancels one of run's wait conditions for actor. The caller
// checked actor may control the run.
func (s *Service) CancelRunWait(ctx context.Context, run domain.RunID, wait string, actor domain.MemberID) (protocol.WaitCondition, error) {
	if wait == "" {
		return protocol.WaitCondition{}, invalid("wait_id is required")
	}
	w, err := s.store.GetRunWait(ctx, wait)
	if err != nil {
		return protocol.WaitCondition{}, err
	}
	if w.OwnerRunID != run {
		return protocol.WaitCondition{}, fmt.Errorf("store: wait %s: %w", wait, store.ErrNotFound)
	}
	if err = s.endWaits(ctx, run, wait, protocol.WaitCancelled, actor, time.Time{}); err != nil {
		return protocol.WaitCondition{}, err
	}
	if w, err = s.store.GetRunWait(ctx, wait); err != nil {
		return protocol.WaitCondition{}, err
	}
	return waitProto(w)
}

// RunWaits is run's latest revision of wait conditions, live or ended.
func (s *Service) RunWaits(ctx context.Context, run domain.RunID) ([]protocol.WaitCondition, error) {
	byRun, err := s.RunWaitsOf(ctx, []domain.RunID{run})
	return byRun[run], err
}

// RunWaitsOf is RunWaits of each of runs, in one read.
func (s *Service) RunWaitsOf(ctx context.Context, runs []domain.RunID) (map[domain.RunID][]protocol.WaitCondition, error) {
	byRun, err := s.store.RunWaitConditionsOf(ctx, runs)
	if err != nil {
		return nil, err
	}
	out := make(map[domain.RunID][]protocol.WaitCondition, len(byRun))
	for run, waits := range byRun {
		for _, w := range waits {
			p, err := waitProto(w)
			if err != nil {
				return nil, err
			}
			out[run] = append(out[run], p)
		}
	}
	return out, nil
}

func waitProto(w *store.RunWait) (protocol.WaitCondition, error) {
	out := protocol.WaitCondition{
		ID: w.ID, Revision: w.Revision, Spec: w.Spec, Kind: w.Kind, Repo: w.Repo, Number: w.Number, RunID: string(w.TargetRun),
		State: w.WaitState, Outcome: w.Outcome, Summary: w.Summary, Detail: w.Detail, HeadSHA: w.HeadSHA, CreatedAt: stamp(&w.CreatedAt),
		LastCheckedAt: stamp(w.LastCheckAt), SourceCheckedAt: stamp(w.SourceCheckedAt), NextCheckAt: stamp(w.NextCheckAt),
		ConsecutiveFailures: w.Failures, LastError: w.Error, LastErrorAt: stamp(w.ErrorAt), ResolvedAt: stamp(w.ResolvedAt),
		DeliveredAt: stamp(w.DeliveredAt), DeliveryAttempts: w.DeliveryAttempts, LastDeliveryError: w.DeliveryError,
		ExpiresAt: stamp(&w.ExpiresAt), EndedCause: w.Cause, EndedByMemberID: string(w.EndedBy),
	}
	if err := json.Unmarshal(w.Observed, &out.Observed); err != nil {
		return protocol.WaitCondition{}, fmt.Errorf("wait %s observed: %w", w.ID, err)
	}
	return out, nil
}

// deliverWaits writes each due wake into its run's inbox. A run that ended
// is not woken; a paused one gets the message, which its resumption wakes
// it for.
func (s *Service) deliverWaits(ctx context.Context) {
	now := s.now()
	due, err := s.store.DueRunWaitDeliveries(ctx, now)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("watch: list due wait wakes", "error", err)
		}
		return
	}
	for _, w := range due {
		if err := s.deliverWait(ctx, w, now); err != nil && ctx.Err() == nil {
			slog.Warn("watch: record a wait wake", "wait", w.ID, "error", err)
		}
	}
}

func (s *Service) deliverWait(ctx context.Context, w *store.RunWait, now time.Time) error {
	owner, err := s.store.GetRun(ctx, w.OwnerRunID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	d := store.WatchDelivery{Channel: protocol.WatchChannelRunInbox, At: now}
	w.DeliveryAttempts++
	switch {
	case owner.Status.Terminal():
		return s.settleWait(ctx, w, d, false, nil)
	case s.notifier == nil:
		return s.settleWait(ctx, w, d, false, errors.New("this server has no run inboxes"))
	}
	// Claimed before the write: an end or a relaunch that commits first
	// makes the claim fail, and the run is not woken.
	lease := now.Add(backoff(w.DeliveryAttempts))
	w.DeliveryNextAt = &lease
	d.Status, d.Detail = protocol.WatchStatusPending, "Writing to the run's inbox"
	if err = s.store.SetRunWaitDelivery(ctx, w, d); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil
		}
		return err
	}
	var link string
	notes, err := s.store.ListWatchNotifications(ctx, w.ID, 1)
	if err != nil {
		return err
	}
	if len(notes) > 0 {
		link = notes[0].Link
	}
	held, err := s.heldWaits(ctx, w.OwnerRunID)
	if err != nil {
		return err
	}
	source, err := s.waitSource(ctx, w)
	if err != nil {
		return err
	}
	key := "wait:" + w.ID + ":" + w.Outcome
	delivered := store.WaitDelivery{Wait: *w, Delivery: s.waitWritten(w.OwnerRunID)}
	delivered.Wait.DeliveredAt, delivered.Wait.DeliveryNextAt, delivered.Wait.DeliveryError = &delivered.Delivery.At, nil, ""
	written, err := s.notifier.NotifyWait(ctx, &delivered, source, waitBody(w, link, held), key)
	if err == nil && written {
		s.waitChanged(context.WithoutCancel(ctx), &delivered.Wait)
		return nil
	}
	if errors.Is(err, store.ErrWaitClaimLost) {
		return nil
	}
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	// A wake for this wait written before it settled and worded differently,
	// by an older server or while other conditions were held. The key is unique per sender, not per recipient,
	// so a message the run sent a peer under it does not count.
	if errors.Is(err, store.ErrIdempotencyConflict) {
		if prior, gerr := s.store.GetRunMessageByIdempotency(ctx, w.OwnerRunID, key); gerr == nil && prior.ToRun == w.OwnerRunID && prior.CorrelationID == w.ID {
			written, err = true, nil
		}
	}
	return s.settleWait(context.WithoutCancel(ctx), w, store.WatchDelivery{Channel: protocol.WatchChannelRunInbox, At: s.now()}, written, err)
}

// waitWritten is the delivery of a wake written to run's inbox now.
func (s *Service) waitWritten(run domain.RunID) store.WatchDelivery {
	d := store.WatchDelivery{Channel: protocol.WatchChannelRunInbox, Status: protocol.WatchStatusDelivered, Detail: "Written to the run's inbox", At: s.now()}
	if s.runs.Paused(run) {
		d.Detail += "; the run is paused and is woken when it resumes"
	}
	return d
}

// settleWait records how a claimed wake ended without its message recording
// it: written before, not written because the run ended, or failed and due
// again.
func (s *Service) settleWait(ctx context.Context, w *store.RunWait, d store.WatchDelivery, written bool, err error) error {
	now := d.At
	switch {
	case written:
		w.DeliveredAt, w.DeliveryNextAt, w.DeliveryError = &now, nil, ""
		d = s.waitWritten(w.OwnerRunID)
	case err == nil:
		w.DeliveryNextAt, w.DeliveryError = nil, "Not delivered: the run ended"
		d.Status, d.Detail = protocol.WatchStatusCleared, w.DeliveryError
	default:
		next := now.Add(backoff(w.DeliveryAttempts))
		w.DeliveryNextAt, w.DeliveryError = &next, err.Error()
		d.Status, d.Detail = protocol.WatchStatusPending, "Retrying: "+err.Error()
	}
	if err := s.store.SetRunWaitDelivery(ctx, w, d); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil
		}
		return err
	}
	s.waitChanged(ctx, w)
	return nil
}

// waitChanged tells readers of w's run to read its waits again.
func (s *Service) waitChanged(ctx context.Context, w *store.RunWait) {
	_, err := s.bus.Publish(ctx, events.Event{
		WorkspaceID: w.WorkspaceID, RunID: w.OwnerRunID,
		Payload: events.RunWaitChangedPayload{RunID: w.OwnerRunID, WorkspaceID: w.WorkspaceID, WaitID: w.ID, State: w.WaitState},
	})
	if err != nil && ctx.Err() == nil {
		slog.Warn("watch: publish run.wait.changed", "wait", w.ID, "error", err)
	}
}

// waitSource is the session whose text the wake of w quotes, by which its
// reader reads it: the detail of a wait on a run is the waited-on session's
// reason or report, and of a pull request wait check names from workflow
// files the session the pull request reads as written by (carry
// PullRequestWriter) can write. A wake that quotes no detail, as of a wait
// on a commit's checks, or a failed read's, has none.
func (s *Service) waitSource(ctx context.Context, w *store.RunWait) (domain.RunID, error) {
	switch {
	case w.Detail == "" || w.WaitState == protocol.WaitError:
		return "", nil
	case w.TargetRun != "":
		return w.TargetRun, nil
	}
	runs, err := s.store.PullRequestRuns(ctx, w.Repo, w.Number)
	if err != nil {
		return "", fmt.Errorf("read the sessions behind wait %s: %w", w.ID, err)
	}
	return s.carried.PullRequestWriter(ctx, runs), nil
}
