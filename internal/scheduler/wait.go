package scheduler

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// WaitCondition is one durable condition a run's waiting report named, as
// the scheduler reads it.
type WaitCondition struct {
	// Spec is the condition as the agent wrote it, such as
	// pr:owner/repo#12:checks.
	Spec string
	// Kind is a protocol.WaitKind* value.
	Kind      string
	CreatedAt time.Time
	// State is pending, resolved, cancelled, superseded, expired or error.
	State string
	// Summary is the source's last observed status.
	Summary string
	// LastCheckedAt is the last read attempt, SourceCheckedAt the last
	// successful one, NextCheckAt the next attempt.
	LastCheckedAt, SourceCheckedAt, NextCheckAt time.Time
	ConsecutiveFailures                         int
	LastError                                   string
	// ResolvedAt is when the condition left pending, including by expiring
	// or erroring.
	ResolvedAt        time.Time
	DeliveredAt       time.Time
	LastDeliveryError string
	// ReadySince is when a read first said a merged wait's pull request can
	// merge and is not queued, unbroken since; zero when the last read did
	// not say so. QueueCheckedAt is when the merge queue last answered.
	ReadySince, QueueCheckedAt time.Time
}

// name is the condition as every member of the workspace reads it: its spec
// can name a repository, branch or session some of them may not see, and
// stays in the run's wait_conditions, which are filtered for each reader.
func (c WaitCondition) name() string { return waitName[c.Kind] }

var waitName = map[string]string{
	protocol.WaitKindPRMerged:       "a pull request's merge",
	protocol.WaitKindPRChecks:       "a pull request's checks",
	protocol.WaitKindCommitChecks:   "a commit's checks",
	protocol.WaitKindRunFinished:    "another session's end",
	protocol.WaitKindRunReported:    "another session's report",
	protocol.WaitKindTerminalExited: "a terminal command's exit",
	protocol.WaitKindTime:           "a set time",
}

// WaitConditions reads a run's live conditions and its latest resolved one.
type WaitConditions interface {
	RunWaits(ctx context.Context, run domain.RunID) ([]WaitCondition, error)
}

const (
	waitPending    = "pending"
	waitResolved   = "resolved"
	waitCancelled  = "cancelled"
	waitSuperseded = "superseded"
)

// unreadBound is how long a pending condition's source may go unread
// before the run needs a member.
const unreadBound = time.Hour

// wakeGrace is how long a resolved condition's wake may stay undelivered
// before the run needs a member: past it the agent will not move on its own.
const wakeGrace = 5 * time.Minute

// readyNotQueuedAfter is how long a pull request may stand able to merge
// and not queued before the run that waits for its merge needs a member:
// an agent or a person queues one within minutes of its checks passing.
const readyNotQueuedAfter = 30 * time.Minute

// readyNotQueued is what a run's reason says of such a condition. It names
// no pull request: that it can merge was read with its owner's GitHub
// login, and the reason reaches every member of the workspace, who read
// which one it is under the run's wait conditions if they may.
const readyNotQueued = "a pull request this session waits on can merge and is not queued" + domain.MergeOrQueueIt

// waitBrokenReasonPrefix starts the reason of a run whose wait resolved and
// whose wake was not delivered within wakeGrace.
const waitBrokenReasonPrefix = domain.WaitBrokenReasonPrefix

// classifyWait judges a reported wait by its conditions at now. stranded
// names the conditions the agent will not be woken by: one that left
// pending and whose wake was not delivered within wakeGrace, or one whose
// source went unread for unreadBound, sorted so the store's order does not
// matter. While another condition can still wake the agent, one still
// pending and read or one whose wake is on its way, it names only those
// whose wake was not delivered: each condition wakes the agent for itself,
// so the other's wake does not tell it of these. It holds no
// time or source status, so the reason built from it stays put while the
// run needs a member. A condition that left pending before turn started
// backs no wait reported since: its wake, or the message a member sent in
// its place, started a later turn. Nor does one whose wake was delivered:
// the agent has it, possibly in its own report, so the run waits on the
// agent and no turn may ever start past it. Error is that of the
// highest-ranked condition with one. stall names the fact when every
// stranded condition is one whose pull request can merge and is not queued
// (readyNotQueuedAfter): the source is read and healthy, and nothing moves.
func classifyWait(conditions []WaitCondition, turn, now time.Time) (wait domain.RunWait, stranded string, stall domain.Stall) {
	rank := map[domain.WaitEvidence]int{domain.WaitUnverified: 0, domain.WaitCondition: 1, domain.WaitSourceUnknown: 2, domain.WaitFault: 3}
	wait.Kind = domain.WaitUnverified
	var details, strandedBy, untold []string
	var oldest time.Time
	neverRead, errRank, live, unqueued := false, -1, false, 0
	for _, c := range conditions {
		if c.State == waitCancelled || c.State == waitSuperseded || (c.State != waitPending && (c.ResolvedAt.Before(turn) || !c.DeliveredAt.IsZero())) {
			continue
		}
		kind, detail, errText := domain.WaitCondition, c.name(), ""
		switch {
		// It stands through reads that fail, which keep the last
		// observation, until the source counts as unread.
		case c.State == waitPending && !unreadable(c, now) && !c.ReadySince.IsZero() && now.Sub(c.ReadySince) >= readyNotQueuedAfter:
			// Its source is read and healthy, so the wait is no fault;
			// several such conditions make one reason.
			if c.Summary != "" {
				detail += ": " + c.Summary
			}
			if unqueued == 0 {
				strandedBy = append(strandedBy, readyNotQueued)
			}
			unqueued++
		case c.State == waitPending && fresh(c, now):
			live = true
			if c.Summary != "" {
				detail += ": " + c.Summary
			}
		case c.State == waitPending && unreadable(c, now):
			kind, errText = domain.WaitFault, c.LastError
			detail = "cannot read " + c.name() + " for over " + strings.TrimSuffix(unreadBound.String(), "0m0s") + ", so the agent will not be woken"
			strandedBy = append(strandedBy, detail)
		case c.State == waitPending:
			live = true
			kind, errText = domain.WaitSourceUnknown, c.LastError
			detail += ": status unknown"
			if c.SourceCheckedAt.IsZero() {
				detail = c.name() + ": status never read"
			}
		case now.Sub(c.ResolvedAt) > wakeGrace:
			kind = domain.WaitFault
			detail += " " + ended[c.State] + ", but the agent was not woken"
			strandedBy, untold = append(strandedBy, detail), append(untold, detail)
			errText = c.LastDeliveryError
			if c.State != waitResolved {
				errText = strings.Trim(c.LastError+"; "+errText, "; ")
			}
		default:
			live = true
			detail += ": " + c.State + ", waking the agent"
			if c.State != waitResolved {
				kind, errText = domain.WaitFault, c.LastError
			}
		}
		if rank[kind] > rank[wait.Kind] {
			wait.Kind = kind
		}
		if c.Summary != "" && c.State != waitPending {
			detail += " (" + c.Summary + ")"
		}
		details = append(details, detail)
		if errText != "" && rank[kind] > errRank {
			wait.Error, errRank = errText, rank[kind]
		}
		switch {
		case c.SourceCheckedAt.IsZero():
			neverRead = true
		case oldest.IsZero() || c.SourceCheckedAt.Before(oldest):
			oldest = c.SourceCheckedAt
		}
	}
	wait.Detail = strings.Join(details, "; ")
	if live {
		strandedBy = untold
	}
	slices.Sort(strandedBy)
	strandedBy = slices.Compact(strandedBy)
	stranded = strings.Join(strandedBy, "; ")
	if !live && unqueued > 0 && len(strandedBy) == 1 {
		stall = domain.StallReadyNotQueued
	}
	if !neverRead && !oldest.IsZero() {
		wait.VerifiedAt = &oldest
	}
	return wait, stranded, stall
}

var ended = map[string]string{waitResolved: "resolved", "expired": "expired", "error": "errored"}

// unreadable reports a pending condition whose source has not been read
// for unreadBound since its last successful read or, never read, since it
// was registered: the engine keeps retrying, but the wake it waits for
// cannot be trusted to come.
func unreadable(c WaitCondition, now time.Time) bool {
	since := c.SourceCheckedAt
	if since.IsZero() {
		since = c.CreatedAt
	}
	return !since.IsZero() && now.Sub(since) > unreadBound
}

// fresh reports a pending condition whose source was read without error
// within twice its poll interval.
func fresh(c WaitCondition, now time.Time) bool {
	interval := c.NextCheckAt.Sub(c.LastCheckedAt)
	return c.ConsecutiveFailures == 0 && c.LastError == "" && !c.SourceCheckedAt.IsZero() &&
		interval > 0 && now.Sub(c.SourceCheckedAt) <= 2*interval
}

// conditionsUnread strands a wait whose condition store failed every read
// for unreadBound since the wait was reported.
var conditionsUnread = "cannot read this session's wait conditions for over " + strings.TrimSuffix(unreadBound.String(), "0m0s") + ", so the agent will not be woken"

// runWaitLocked judges the reported wait of a run that is not paused. A
// condition store that cannot be read leaves the wait unknown, never
// unverified, so it does not go stale. Once its reads have failed for
// unreadBound since the later of the first failure and the wait's report,
// the wait is stranded like an unread source. A run that waits on a
// process of its own (ownProcess) has no pull request standing ready and
// unqueued: the process may be what queues it, and its condition stays one
// that can wake the agent. Caller holds s.mu.
func (s *Scheduler) runWaitLocked(ctx context.Context, entry *supervised, ownProcess bool) (domain.RunWait, string, domain.Stall) {
	if s.cfg.WaitConditions == nil {
		return domain.RunWait{Kind: domain.WaitUnverified}, "", ""
	}
	now := time.Now().UTC()
	conditions, err := s.cfg.WaitConditions.RunWaits(ctx, entry.runID)
	if err == nil {
		entry.waitsFailingSince = time.Time{}
	} else {
		if entry.waitsFailingSince.IsZero() {
			entry.waitsFailingSince = now
		}
		wait := domain.RunWait{Kind: domain.WaitSourceUnknown, Detail: "conditions unreadable",
			Error: fmt.Sprintf("scheduler: read the session's wait conditions: %v", err)}
		since := entry.waitsFailingSince
		if entry.idleReportAt.After(since) {
			since = entry.idleReportAt
		}
		if now.Sub(since) > unreadBound {
			wait.Kind, wait.Detail = domain.WaitFault, conditionsUnread
			return wait, conditionsUnread, ""
		}
		// A stall that stands is not ended by reads of the store that fail.
		if entry.stalled == domain.StallReadyNotQueued && !ownProcess {
			return wait, readyNotQueued, domain.StallReadyNotQueued
		}
		return wait, "", ""
	}
	// A stall begins on evidence as fresh as a healthy wait's: the pull
	// request read, and its queue giving a definite answer, within twice
	// the poll interval and no sooner than readyNotQueuedAfter after the
	// first: it may have been queued since an earlier one. Once it stands, the last observation holds it
	// through reads that fail, until the queue has given no definite answer
	// for unreadBound.
	for i, c := range conditions {
		old := 2 * c.NextCheckAt.Sub(c.LastCheckedAt)
		if entry.stalled == domain.StallReadyNotQueued {
			old = unreadBound
		} else if !fresh(c, now) {
			conditions[i].ReadySince = time.Time{}
		}
		if ownProcess || now.Sub(c.QueueCheckedAt) > old || entry.stalled != domain.StallReadyNotQueued && c.QueueCheckedAt.Sub(c.ReadySince) < readyNotQueuedAfter {
			conditions[i].ReadySince = time.Time{}
		}
	}
	return classifyWait(conditions, entry.turnStartedAt, now)
}

// Wait is the evidence behind run's reported wait while it shows activity,
// nil when it shows none.
func (s *Scheduler) Wait(run domain.RunID, activity domain.RunActivity) *domain.RunWait {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[run]; entry != nil && (!entry.paused || !entry.asleepSince.IsZero()) && entry.activity == activity && entry.wait != nil {
		wait := *entry.wait
		return &wait
	}
	return nil
}

// WaitChanged re-derives run's activity after one of its wait conditions
// changed state or delivery.
func (s *Scheduler) WaitChanged(ctx context.Context, run domain.RunID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil {
		return nil
	}
	return s.refreshActivityLocked(ctx, entry)
}

// verifiedStep is how far a wait's last source read must move before the
// run's status is published again to show it.
const verifiedStep = time.Minute

// readSince reports a judgement whose source was read at least
// verifiedStep after the one shown.
func readSince(next, shown *domain.RunWait) bool {
	if next == nil || next.VerifiedAt == nil || shown == nil {
		return false
	}
	return shown.VerifiedAt == nil || next.VerifiedAt.Sub(*shown.VerifiedAt) >= verifiedStep
}

// sameWait reports two judgements that differ at most in when the source
// was last read.
func sameWait(a, b *domain.RunWait) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Kind == b.Kind && a.Detail == b.Detail && a.Error == b.Error
}
