package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// legalTransition encodes the run lifecycle table. Any state that holds a
// record may be closed as merged or abandoned on a human's say-so - live runs
// are stopped first, finished ones re-labeled. Final dispositions never
// transition.
func legalTransition(from, to domain.RunStatus) bool {
	if !to.Valid() {
		return false
	}
	switch to {
	case domain.RunMerged, domain.RunAbandoned:
		return true
	}
	if from.Final() || !from.Valid() {
		return false
	}
	switch to {
	case domain.RunProvisioning:
		return from == domain.RunQueued
	case domain.RunRunning:
		// Provisioned, a stalled-but-alive run whose activity resumed, or a
		// running run whose reason changes.
		return from == domain.RunProvisioning || from == domain.RunNeedsAttention || from == domain.RunRunning
	case domain.RunNeedsAttention:
		// A live run stalls while the agent still has a container; a launch
		// held to a carried start waits for its owner with none.
		return from == domain.RunProvisioning || from == domain.RunRunning || from == domain.RunNeedsAttention
	case domain.RunCompleted:
		return from == domain.RunRunning || from == domain.RunNeedsAttention
	case domain.RunFailed:
		return from == domain.RunProvisioning || from == domain.RunRunning ||
			from == domain.RunNeedsAttention
	case domain.RunInterrupted:
		return from == domain.RunQueued || from == domain.RunProvisioning ||
			from == domain.RunRunning || from == domain.RunNeedsAttention
	}
	return false
}

// maxPublicRunStatusReason bounds user-visible status details other than an
// agent's needs-input question. Setup output
// is never part of the public reason, even when a non-Docker runtime includes
// it in an error string.
const maxPublicRunStatusReason = 256

func publicRunStatusReason(reason string) string {
	var notes []string
	for {
		reason = strings.TrimSpace(reason)
		base, note := withoutCleanupNote(reason)
		if note == "" {
			break
		}
		notes = append(notes, note)
		reason = base
	}
	reason = publicReasonWithoutNotes(reason)
	for _, note := range slices.Backward(notes) {
		// Redaction and the length cap apply to the reason, never the note.
		public := []rune(reason)
		if room := maxPublicRunStatusReason - len("; "+note); len(public) > room {
			head := room * 2 / 5
			tail := room - head - 5
			public = append(append(public[:head:head], []rune(" ... ")...), public[len(public)-tail:]...)
		}
		reason = withCleanupNote(string(public), note)
	}
	return reason
}

// publicReasonWithoutNotes is the public form of a trimmed reason that ends
// in no cleanup note.
func publicReasonWithoutNotes(reason string) string {
	for _, w := range waitingPrefixes {
		if rest, ok := strings.CutPrefix(reason, w.prefix); ok {
			reason = rest
			break
		}
	}
	if reason == agentstatus.ReasonIdle {
		return turnEndedReason
	}
	if strings.HasPrefix(reason, needsInputReasonPrefix) {
		// The agent's question, already bounded by its summary limit,
		// shows whole.
		return reason
	}
	// Match the markers with ASCII case conversion.
	ascii := []byte(reason)
	for i, c := range ascii {
		if 'A' <= c && c <= 'Z' {
			ascii[i] = c + 'a' - 'A'
		}
	}
	lower := string(ascii)
	redactedSetup := false
	for _, marker := range []string{"setup script exited ", "release setup gate exited ", "probe setup gate"} {
		if i := strings.Index(lower, marker); i >= 0 {
			if marker == "probe setup gate" {
				reason = strings.TrimSpace(reason[:i+len(marker)]) + " failed"
			} else {
				end := i + len(marker)
				for end < len(reason) && reason[end] >= '0' && reason[end] <= '9' {
					end++
				}
				reason = strings.TrimSpace(reason[:end])
			}
			redactedSetup = true
			break
		}
	}
	if !redactedSetup {
		for _, marker := range []string{"setup script", "release setup gate"} {
			if i := strings.Index(lower, marker); i >= 0 {
				reason = strings.TrimSpace(reason[:i+len(marker)]) + " failed"
				break
			}
		}
	}
	// Strip only the VM launch wrappers, after setup output is redacted
	// and before the length cap can cut the guest's diagnosis.
	start := strings.TrimPrefix(reason, "provisioning: ")
	if cause, ok := strings.CutPrefix(start, "start container: "); ok {
		cause = strings.TrimPrefix(cause, runtime.ErrStartLater.Error()+": ")
		if boot, ok := strings.CutPrefix(cause, "vm runtime: VM "); ok {
			if _, detail, ok := strings.Cut(boot, " failed to boot: "); ok && detail != "" {
				reason = "provisioning: " + detail
			}
		}
	}
	// Drop the scheduler wrapper before eliding a long image error so the
	// registry reference fits alongside the refusal at the end.
	if detail, ok := strings.CutPrefix(reason, "provisioning: scheduler: image user: "); ok && utf8.RuneCountInString(reason) > maxPublicRunStatusReason {
		reason = "provisioning: " + detail
	}
	if runes := []rune(reason); len(runes) > maxPublicRunStatusReason {
		// Wrapped errors put the root cause last ("... exec: \"claude\":
		// executable file not found"); elide the middle so both the failing
		// step and the cause survive the cap.
		head := maxPublicRunStatusReason * 2 / 5
		tail := maxPublicRunStatusReason - head - 5
		reason = string(runes[:head]) + " ... " + string(runes[len(runes)-tail:])
	}
	return reason
}

// Cleanup diagnostics cross the public API boundary. Keep an allowlist rather
// than truncating raw errors: runtime and filesystem errors may contain host
// paths, command output or credentials. The detailed error stays in server logs.
const (
	cleanupEvidenceError = "Evidence preservation failed; cleanup will retry"
	cleanupKeptError     = "Evidence preservation failed; cleanup stopped retrying and keeps the sandbox until the session is deleted"
	cleanupRuntimeError  = "Execution cleanup failed; cleanup will retry"
	cleanupStateError    = "Cleanup state persistence failed; cleanup will retry"
	cleanupLookupError   = "Execution ownership lookup failed; cleanup will retry"
	cleanupUnknownError  = "Execution cleanup failed; see server logs"
)

func publicCleanupError(cause string) string {
	switch {
	case cause == "", cause == cleanupEvidenceError, cause == cleanupKeptError, cause == cleanupRuntimeError,
		cause == cleanupStateError, cause == cleanupLookupError, cause == cleanupUnknownError:
		return cause
	case strings.HasPrefix(cause, domain.WorkNotCapturedPrefix):
		// captureCause bounds and redacts the boot's error as a reason.
		return publicRunStatusReason(cause)
	default:
		return cleanupUnknownError
	}
}

func (s *Scheduler) recordCleanupError(entry *supervised, cause string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recordCleanupErrorLocked(entry, cause)
}

// recordCleanupErrorLocked keeps the live cause even if its durable write
// fails, just like the ownership marker. Caller must hold s.mu.
func (s *Scheduler) recordCleanupErrorLocked(entry *supervised, cause string) {
	if entry == nil || s.runs[entry.runID] != entry {
		return
	}
	cause = entry.evidenceCause(publicCleanupError(cause))
	entry.cleanupError = cause
	if err := s.persistRetainedSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: persist cleanup diagnostic", "run", entry.runID, "error", err)
	}
}

func (s *Scheduler) recordRunCleanupError(run domain.RunID, cause string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[run]; entry != nil {
		s.recordCleanupErrorLocked(entry, cause)
		return
	}
	sc, err := s.readSidecar(run)
	if err != nil || sc.RunID != string(run) {
		// Never replace corrupt or unknown ownership with a diagnostic.
		slog.Warn("scheduler: read ownership for cleanup diagnostic", "run", run, "error", err)
		return
	}
	sc.CleanupError = publicCleanupError(cause)
	if err := s.persistRetainedSidecar(sc); err != nil {
		slog.Warn("scheduler: persist cleanup diagnostic", "run", run, "error", err)
	}
}

// finishCause is what moved a run to its status, which decides the
// outcome_unseen and finish_unopened flags the row and its run.status event
// carry. The transition's actor cannot stand in for it: a launch passes the
// launching member, so a provisioning failure carries an actor who ended
// nothing.
type finishCause int

const (
	// causeUnattended is a change no member asked for: an exit, a failure or a
	// restart.
	causeUnattended finishCause = iota
	// causeReported is an agent's success or failure report.
	causeReported
	// causeMember is a close or kill a member asked for.
	causeMember
	// causeParent is a close a parent asked for, written only while the
	// child is attached to it.
	causeParent
	// causeHeld is a start held for the run's owner, which the row
	// records.
	causeHeld
	// causeStarted is a new sandbox of the run that started, which ends a
	// hold of its start.
	causeStarted
)

// memberCause is the cause of a close or kill asked for by actor. CloseRun
// and Kill carry the member.
func memberCause(actor domain.MemberID) finishCause {
	if actor == "" {
		return causeUnattended
	}
	return causeMember
}

// transitionLocked persists a legal status change via UpdateRunStatus and
// publishes the run.status event. The caller must hold s.mu; from must be
// the run's current status.
func (s *Scheduler) transitionLocked(ctx context.Context, run domain.RunID, workspace domain.WorkspaceID, from, to domain.RunStatus, reason string, actor domain.MemberID) error {
	return s.transitionOutcomeLocked(ctx, run, workspace, from, to, reason, actor, causeUnattended)
}

// firstStart marks the context of the status change that records a
// session started: the first once the sandbox of a session whose agent
// never started is up.
type firstStart struct{}

// transitionOutcomeLocked also marks a newly reported outcome unseen and
// unopened, including a nonterminal interactive park. Other transitions
// clear outcome_unseen and leave finish_unopened set only on a terminal
// status no member asked for; a same-status write keeps both. Every
// transition derives the run's activity (activityLocked).
func (s *Scheduler) transitionOutcomeLocked(ctx context.Context, run domain.RunID, workspace domain.WorkspaceID, from, to domain.RunStatus, reason string, actor domain.MemberID, cause finishCause) error {
	if !legalTransition(from, to) {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, from, to)
	}
	now := time.Now().UTC()
	var startedAt, finishedAt *time.Time
	e := s.runs[run]
	if to == domain.RunRunning && from == domain.RunProvisioning || ctx.Value(firstStart{}) != nil && to.Live() {
		startedAt = &now
	}
	if to.Terminal() && !from.Terminal() {
		finishedAt = &now
	}
	// A turn ends when the run parks, or when a turn shown on a parked run
	// (turnShown) gives way to another reason, which keeps the status.
	// Mail read as owed during the turn is not owed at its end.
	// A transition that fails leaves both as they were.
	unsettle := func() {}
	if e != nil && (from != to || e.midTurn && !turnShown(reason)) {
		oldParked, oldOwed, oldBehind := e.parkedSince, e.owedWake, e.behindTurn
		e.parkedSince, e.owedWake, e.behindTurn = now, "", ""
		unsettle = func() { e.parkedSince, e.owedWake, e.behindTurn = oldParked, oldOwed, oldBehind }
	}
	d, err := s.activityLocked(ctx, run, e, to, reason)
	if err != nil {
		unsettle()
		return err
	}
	public, activity := d.reason, d.activity
	// The child-runs reason Cloudfield wrote stays its own while the run shows it.
	var workersReason string
	if e != nil {
		switch {
		case d.workers:
			workersReason = public
		case public == e.workersReason:
			workersReason = e.workersReason
		}
		// A stale marker is harmless: it only claims the reason it names.
		// A stall's marker is written before the row that shows it and
		// cleared after the row that ends it, so a crash between the two
		// leaves a row recovery can read.
		stalled, under := d.stalled, d.under
		if d.stalled == "" {
			stalled, under = e.stalled, e.stalledOver
		}
		if to.Live() && (workersReason != e.workersReason || stalled != e.stalled || under != e.stalledOver) {
			next := e.sidecar()
			next.WorkersReason, next.Stalled, next.StalledOver = workersReason, stalled, under
			if d.stalled != "" {
				next.StalledReason = public
			}
			if writeErr := s.writeSidecar(next); writeErr != nil {
				unsettle()
				return fmt.Errorf("scheduler: persist the subsessions reason: %w", writeErr)
			}
		}
	}
	write := s.cfg.Store.UpdateRunStatus
	switch cause {
	case causeReported:
		write = s.cfg.Store.FinishRunReported
	case causeMember:
		write = s.cfg.Store.FinishRunByMember
	case causeParent:
		write = s.cfg.Store.FinishRunForParent
	case causeStarted:
		write = s.cfg.Store.StartedRunStatus
	case causeHeld:
		held := ""
		if e != nil {
			held = string(e.heldReason)
		}
		write = func(c context.Context, id domain.RunID, st domain.RunStatus, why string, act domain.RunActivity, began, ended *time.Time) (store.RunStatusStamp, error) {
			return s.cfg.Store.HoldRunForOwner(c, id, st, why, act, began, ended, held)
		}
	}
	stamp, err := write(ctx, run, to, public, activity, startedAt, finishedAt)
	if err != nil {
		unsettle()
		return err
	}
	if e != nil && cause == causeReported && reason == reportedSuccessReason && to.Live() && e.laterReport != "" && e.laterReport == e.idleReportID {
		later, changed, laterErr := s.cfg.Store.SetRunReview(ctx, run, domain.ReviewLater, domain.ReviewReady)
		switch {
		case laterErr != nil:
			slog.Warn("scheduler: put a success off again", "run", run, "error", laterErr)
		case changed:
			stamp.StatusSeq, stamp.Review, stamp.ReviewChangedAt = later.StatusSeq, later.Review, later.ReviewChangedAt
		}
	}
	if to.Terminal() {
		s.takePublishRefusalsLocked(ctx, run, workspace)
	}
	s.judgeExposed(ctx, run, to)
	payload := events.RunStatusPayload{
		From: from, To: to, Reason: public, Warning: d.warning, Activity: activity, Cause: d.cause, Wait: d.wait, Stalled: d.stalled, StatusSeq: stamp.StatusSeq,
		OutcomeUnseen: stamp.OutcomeUnseen, FinishUnopened: stamp.FinishUnopened,
		Review: stamp.Review, ReviewChangedAt: stamp.ReviewChangedAt, HeldSince: stamp.HeldSince,
	}
	if e != nil {
		payload.Reread = from == to && e.activity == activity && e.reason == public && e.warned == d.warning && e.cause == d.cause &&
			d.wait != nil && sameWait(d.wait, e.wait)
		// A state the rule does not replace, such as a disconnected agent,
		// is one no wake reaches: what was read as owed before it is not
		// owed the moment it ends, and the ten minutes run from its end.
		if d.stalled == "" && (!owedWakeShows(activity) || e.stalled == "" && !owedWakeShows(e.activity)) {
			e.parkedSince, e.owedWake = now, ""
		}
		s.timedActivityLocked(e, activity, now)
		e.status, e.reason, e.warned, e.activity, e.cause, e.wait = to, public, d.warning, activity, d.cause, d.wait
		// The raw reason says so whatever the run shows: a parent's reads
		// "waiting for 1 subsession", and an agent's summary is never raw.
		e.midTurn = to == domain.RunNeedsAttention && turnShown(reason)
		ended := e.stalled != "" && d.stalled == ""
		e.stalled, e.stalledOver = d.stalled, d.under
		e.workersReason = workersReason
		if ended && to.Live() {
			if err := s.writeSidecar(e.sidecar()); err != nil {
				slog.Warn("scheduler: clear a stall's marker", "run", run, "error", err)
			}
		}
		if startedAt != nil {
			e.startedAt = now
		}
		if to.Terminal() {
			e.agentReport = agentstatus.Report{}
		}
	}
	// The terminal row is the durable invalidation: the sidecar drops the
	// set. Memory keeps it for a relaunch that thaws the same frozen agent,
	// which can still answer it. Every end publishes the empty set, because
	// after a restart this process cannot know what the last one showed.
	if to.Terminal() && (!from.Terminal() || e != nil && (len(e.pendingInputs) != 0 || len(e.sudo) != 0 || e.inputPublishPending)) {
		if e != nil {
			e.inputPublishPending = false
		}
		publishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		s.publish(publishCtx, events.Event{
			WorkspaceID: workspace,
			RunID:       run,
			ActorID:     actor,
			Payload:     events.RunInputPayload{PendingInputs: []domain.RunInputRequest{}},
		})
		cancel()
	}
	s.publish(ctx, events.Event{
		WorkspaceID: workspace,
		RunID:       run,
		ActorID:     actor,
		Payload:     payload,
	})
	return nil
}

// publish sends an event on the bus; failures are logged, never fatal -
// the store, not the bus, is the source of truth.
func (s *Scheduler) publish(ctx context.Context, e events.Event) {
	if _, err := s.cfg.Bus.Publish(ctx, e); err != nil {
		slog.Warn("scheduler: publish event failed",
			"type", e.Payload.EventType(), "run", e.RunID, "error", err)
	}
}

// publishAgentNote publishes a timeline note on run that names what run's
// agent chose, such as its branch or conversation, tagged AgentNamed.
func (s *Scheduler) publishAgentNote(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, actor domain.MemberID, message string) {
	s.publish(ctx, events.Event{WorkspaceID: workspace, RunID: run, ActorID: actor,
		Payload: events.TimelinePayload{Kind: events.TimelineNote, Message: message, AgentNamed: true}})
}

func (s *Scheduler) publishTimeline(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, actor domain.MemberID, kind events.TimelineKind, message string) {
	s.publish(ctx, events.Event{
		WorkspaceID: workspace,
		RunID:       run,
		ActorID:     actor,
		Payload:     events.TimelinePayload{Kind: kind, Message: message},
	})
}

// sidecar is the durable per-run supervision state at
// <StateDir>/<run-id>.json. An older file's session_id key is ignored on
// decode; the run's workspace is read off the run row (entryFromSidecar).
type sidecar struct {
	RunID string `json:"run_id"`
	// TerminalMember identifies a member-terminal reference kept outside the
	// run sidecar directory. It is never populated for run supervision.
	TerminalMember string `json:"terminal_member,omitempty"`
	ContainerID    string `json:"container_id"`
	// HelperHost is the session a run that is a helper runs beside, and
	// HelperLinks the host socket each vsock port of its place reaches.
	HelperHost       domain.RunID      `json:"helper_host,omitempty"`
	HelperLinks      map[uint32]string `json:"helper_links,omitempty"`
	WorkspaceID      string            `json:"workspace_id"`
	Mode             domain.LaunchMode `json:"mode,omitempty"`
	AppServer        bool              `json:"app_server,omitempty"`
	AgentStartedAt   time.Time         `json:"agent_started_at,omitzero"`
	ServerTurn       bool              `json:"server_turn,omitempty"`
	IdleWake         bool              `json:"idle_wake,omitempty"`
	Paused           bool              `json:"paused"`
	DiskHeld         bool              `json:"disk_held,omitempty"`
	PauseNote        string            `json:"pause_note,omitempty"`
	PauseUnconfirmed bool              `json:"pause_unconfirmed,omitempty"`
	MemorySaved      uint64            `json:"memory_saved,omitempty"`
	KillRequested    bool              `json:"kill_requested"`
	Retained         bool              `json:"retained,omitempty"` // with RetainedUntil, only in files older servers wrote
	RetainedUntil    *time.Time        `json:"retained_until,omitempty"`
	DestroyPending   bool              `json:"destroy_pending,omitempty"`
	EvidencePending  bool              `json:"evidence_pending,omitempty"`
	CaptureAttempts  int               `json:"capture_attempts,omitempty"`
	CaptureRetryAt   time.Time         `json:"capture_retry_at,omitzero"`
	CaptureWaived    bool              `json:"capture_waived,omitempty"`
	CleanupError     string            `json:"cleanup_error,omitempty"`
	RunUser          string            `json:"run_user,omitempty"`
	Home             string            `json:"home,omitempty"`
	Scoped           bool              `json:"scoped,omitempty"`
	// LoginMember is the account owner whose login paths the container
	// mounts, empty when it mounts none.
	LoginMember string `json:"login_member,omitempty"`
	// LoginID is LoginMember's added login the container mounts.
	LoginID         domain.LoginID           `json:"login_id,omitempty"`
	Reporter        harness.Reporter         `json:"reporter,omitempty"`
	Egress          bool                     `json:"egress,omitempty"`
	AgentState      agentstatus.State        `json:"agent_state,omitempty"`
	AgentReason     string                   `json:"agent_reason,omitempty"`
	AgentTools      bool                     `json:"agent_tools,omitempty"`
	AgentUsageLimit bool                     `json:"agent_usage_limit,omitempty"`
	TurnStartedAt   *time.Time               `json:"turn_started_at,omitempty"`
	BetweenTurns    bool                     `json:"between_turns,omitempty"`
	PendingInputs   []domain.RunInputRequest `json:"pending_inputs,omitempty"`
	// InputOpenedAt is when each of PendingInputs opened, in their order.
	InputOpenedAt       []time.Time      `json:"input_opened_at,omitempty"`
	InputStartedAt      *time.Time       `json:"input_started_at,omitempty"`
	InputPublishPending bool             `json:"input_publish_pending,omitempty"`
	ReportedOutcome     domain.RunStatus `json:"reported_outcome,omitempty"`
	IdleReason          string           `json:"blocked_reason,omitempty"`
	IdleShown           bool             `json:"blocked_shown,omitempty"`
	IdleReportID        string           `json:"blocked_report_id,omitempty"`
	IdleReportAt        *time.Time       `json:"blocked_report_at,omitempty"`
	IdleAnsweredAt      *time.Time       `json:"blocked_answered_at,omitempty"`
	IdleNoticeAt        *time.Time       `json:"idle_notice_at,omitempty"`
	IdleLaterReport     string           `json:"idle_later_report,omitempty"`
	WorkersReason       string           `json:"workers_reason,omitempty"`
	// Stalled names the fact that made the run need a member, and
	// StalledOver is the raw reason its reason replaced.
	Stalled domain.Stall `json:"stalled,omitempty"`
	// StalledReason is the public reason the stall shows: the marker
	// stands for a row with that reason and no other.
	StalledReason    string         `json:"stalled_reason,omitempty"`
	StalledOver      string         `json:"stalled_over,omitempty"`
	RelaunchedAt     *time.Time     `json:"relaunched_at,omitempty"`
	ExitObserved     bool           `json:"exit_observed"`
	ExitCode         int            `json:"exit_code"`
	EvidenceIdentity string         `json:"evidence_identity,omitempty"`
	BridgeDigest     string         `json:"bridge_digest,omitempty"`
	WorkerLayout     string         `json:"worker_layout,omitempty"`
	BridgePath       string         `json:"bridge_path,omitempty"`
	CoordDir         string         `json:"coord_dir,omitempty"`
	GitAuthorEmail   string         `json:"git_author_email,omitempty"`
	AdapterHarness   string         `json:"adapter_harness,omitempty"`
	HarnessIntent    *harnessIntent `json:"harness_intent,omitempty"`
	// AgentSessionID is the agent's own session, from the session host or
	// the agent's status reports. AgentCost copies that session's charged
	// cost from the session's row (store.RunAgentCost) for an older server
	// and for the copy a retried update makes; AgentCostUnknown keeps that
	// copy from reading a cost the row does not know as zero. AgentExec is
	// the managed exec of a driver that hosts the agent outside the primary
	// PTY, which every reattach stops before starting a fresh one.
	AgentSessionID string                `json:"agent_session_id,omitempty"`
	SideBoundary   *standardSideBoundary `json:"standard_side_boundary,omitempty"`
	// ConversationError is why the conversation AgentSessionID names is
	// not open: an Enhanced agent did not restore it, or a Standard
	// session's terminal runs a shell. None is open until a person opens
	// one. Resumable says Cloudfield can bring a Standard session's back
	// by itself.
	ConversationError string `json:"conversation_error,omitempty"`
	Resumable         bool   `json:"conversation_resumable,omitempty"`
	// ConversationChosen says a person once started a conversation in place
	// of one the session recorded: the session had its task, whatever the
	// item log shows.
	ConversationChosen bool `json:"conversation_chosen,omitempty"`
	// OwnConversation is AgentSessionID while it names a conversation the
	// Enhanced host started and the agent's terminal never held.
	OwnConversation string `json:"own_conversation,omitempty"`
	// RefusedTurns and RefusedSince are supervised's refusedTurns and
	// refusedSince.
	RefusedTurns     int                   `json:"refused_turns,omitempty"`
	RefusedSince     time.Time             `json:"refused_since,omitzero"`
	AgentCost        float64               `json:"agent_cost,omitempty"`
	AgentCostUnknown bool                  `json:"agent_cost_unknown,omitempty"`
	AgentExec        *runtime.ExecIdentity `json:"agent_exec,omitempty"`
	// AgentKeeper reattaches to the keeper AgentExec runs. An older server
	// ignores it and stops AgentExec.
	AgentKeeper *keeperRecord `json:"agent_keeper,omitempty"`
	Switch      *switchIntent `json:"switch,omitempty"`
	AccountSwap *accountSwap  `json:"account_swap,omitempty"`
	UsageLimit  string        `json:"usage_limit,omitempty"`
	// AsleepSince is when idleness stopped the container, AsleepCard a sleep
	// that began with a request the agent waits on; WakeError is the
	// last wake's failure, and LoadError the boot error of a saved memory
	// the runtime kept but a wake could not load.
	AsleepSince *time.Time `json:"asleep_since,omitempty"`
	AsleepSaved bool       `json:"asleep_saved,omitempty"`
	AsleepCard  bool       `json:"asleep_card,omitempty"`
	WakeError   string     `json:"wake_error,omitempty"`
	LoadError   string     `json:"load_error,omitempty"`
	// Spare is what the next server takes a spare session up by.
	Spare *spareRecord `json:"spare,omitempty"`
	// Starting is the build of a new sandbox under way, written before the
	// row is claimed for it. StartError is why the last build failed or was
	// refused. PersonPaused is a person's pause, which outlives the sandbox.
	// EndedBefore is how the session had ended before a resume reopened it,
	// kept until a sandbox starts.
	Starting     *startIntent `json:"starting,omitempty"`
	StartError   string       `json:"start_error,omitempty"`
	ReturnWaits  *returnWait  `json:"return_waits,omitempty"`
	PersonPaused bool         `json:"person_paused,omitempty"`
	EndedBefore  *endedBefore `json:"ended_before,omitempty"`
	// Ending is the end under way, written before its agent stops.
	Ending *endIntent `json:"ending,omitempty"`
	// Withdrawn is the text of the request the last release withdrew, until
	// a new sandbox's line says it.
	Withdrawn string `json:"withdrawn,omitempty"`
	// DiskNoticed, DiskFull and DiskAllowance are what the disk guard
	// decided about the sandbox. A file without them is from a server that
	// had no disk limit.
	DiskNoticed   bool  `json:"disk_noticed,omitempty"`
	DiskFull      bool  `json:"disk_full,omitempty"`
	DiskAllowance int64 `json:"disk_allowance,omitempty"`
	// RevivedAt is when the session last fell asleep because its VM died.
	RevivedAt time.Time `json:"revived_at,omitzero"`
	// Timed is the clock of the session's timed release.
	Timed timedClock `json:"timed,omitzero"`
}

// sidecar snapshots the entry's durable state. Caller must hold s.mu.
func (e *supervised) sidecar() sidecar {
	var stalledReason string
	if e.stalled != "" {
		stalledReason = e.reason
	}
	var inputStartedAt *time.Time
	pendingInputs := e.pendingInputs
	var inputOpenedAt []time.Time
	inputPublishPending := e.inputPublishPending
	if (len(pendingInputs) != 0 || inputPublishPending) && !e.status.Terminal() && !e.exitObserved && !e.destroyPending {
		started := e.startedAt
		inputStartedAt = &started
	} else {
		pendingInputs = nil
		inputPublishPending = false
	}
	for _, request := range pendingInputs {
		inputOpenedAt = append(inputOpenedAt, e.inputOpened[request])
	}
	var swap *accountSwap
	if e.accountSwap != nil {
		copied := *e.accountSwap
		swap = &copied
	}
	timed := e.timed
	if !timed.Finished.IsZero() {
		timed.Used = e.lastUsed
		if e.asleepSince.IsZero() {
			timed.Seen = time.Now().UTC()
		}
	}
	var relaunchedAt, idleReportAt, answeredAt, noticeAt, turnStartedAt, asleepSince *time.Time
	if t := e.asleepSince; !t.IsZero() {
		asleepSince = &t
	}
	var wakeError string
	if e.wakeErr != nil {
		wakeError = e.wakeErr.Error()
	}
	if t := e.relaunchedAt; !t.IsZero() {
		relaunchedAt = &t
	}
	if t := e.turnStartedAt; !t.IsZero() {
		turnStartedAt = &t
	}
	if t := e.idleReportAt; !t.IsZero() {
		idleReportAt = &t
	}
	if t := e.noticeAt; !t.IsZero() {
		noticeAt = &t
	}
	if t := e.answeredAt; !t.IsZero() {
		answeredAt = &t
	}
	var helperHost domain.RunID
	var helperLinks map[uint32]string
	if e.helper != nil {
		helperHost, helperLinks = e.helper.host, e.helper.links
	}
	return sidecar{
		RunID:               string(e.runID),
		ContainerID:         string(e.containerID),
		HelperHost:          helperHost,
		HelperLinks:         helperLinks,
		WorkspaceID:         string(e.workspaceID),
		Mode:                e.launchMode,
		AppServer:           e.appServer,
		AgentStartedAt:      e.agentStartedAt,
		ServerTurn:          e.serverTurn,
		IdleWake:            e.idleWake,
		Paused:              e.paused,
		DiskHeld:            e.diskHeld,
		PauseNote:           e.pauseNote,
		PauseUnconfirmed:    e.pausing,
		MemorySaved:         e.memorySaved,
		KillRequested:       e.killRequested,
		DestroyPending:      e.destroyPending,
		EvidencePending:     e.evidencePending,
		CaptureAttempts:     e.captureRetry.attempts,
		CaptureRetryAt:      e.captureRetry.next,
		CaptureWaived:       e.captureWaived,
		CleanupError:        publicCleanupError(e.cleanupError),
		RunUser:             e.runUser,
		Home:                e.home,
		Scoped:              e.scoped,
		LoginMember:         string(e.loginMember),
		LoginID:             e.loginID,
		Reporter:            e.reporter,
		Egress:              e.egress,
		AgentState:          e.agentReport.State,
		AgentReason:         e.agentReport.Reason,
		AgentTools:          e.agentReport.Tools,
		AgentUsageLimit:     e.agentReport.UsageLimit,
		TurnStartedAt:       turnStartedAt,
		BetweenTurns:        e.betweenTurns,
		PendingInputs:       pendingInputs,
		InputOpenedAt:       inputOpenedAt,
		InputStartedAt:      inputStartedAt,
		InputPublishPending: inputPublishPending,
		ReportedOutcome:     e.reported,
		IdleReason:          e.idleReason,
		IdleShown:           e.idleShown,
		IdleReportID:        e.idleReportID,
		IdleReportAt:        idleReportAt,
		IdleAnsweredAt:      answeredAt,
		IdleNoticeAt:        noticeAt,
		IdleLaterReport:     e.laterReport,
		WorkersReason:       e.workersReason,
		Stalled:             e.stalled,
		StalledReason:       stalledReason,
		StalledOver:         e.stalledOver,
		RelaunchedAt:        relaunchedAt,
		ExitObserved:        e.exitObserved,
		ExitCode:            e.exitCode,
		EvidenceIdentity:    e.evidenceIdentity,
		BridgeDigest:        e.bridgeDigest,
		WorkerLayout:        e.workerLayout,
		BridgePath:          e.bridgePath,
		CoordDir:            e.coordDir,
		GitAuthorEmail:      e.gitAuthorEmail,
		AdapterHarness:      e.adapterHarness,
		HarnessIntent:       e.harnessIntent,
		AgentSessionID:      e.agentSessionID,
		SideBoundary:        e.sideBoundary,
		ConversationError:   e.conversationErr,
		Resumable:           e.resumable,
		ConversationChosen:  e.conversationChosen,
		OwnConversation:     e.ownConversation,
		RefusedTurns:        e.refusedTurns,
		RefusedSince:        e.refusedSince,
		AgentCost:           e.agentCost,
		AgentCostUnknown:    e.agentCostUnknown,
		AgentExec:           e.agentExec,
		AgentKeeper:         e.agentKeeper,
		Switch:              e.switchIntent,
		AccountSwap:         swap,
		UsageLimit:          e.usageLimit,
		AsleepSince:         asleepSince,
		AsleepSaved:         e.asleepSaved,
		AsleepCard:          e.asleepCard,
		WakeError:           wakeError,
		LoadError:           e.loadErr,
		Spare:               e.spare.record(),
		Starting:            e.starting,
		StartError:          e.startErr,
		ReturnWaits:         e.returnWaits,
		PersonPaused:        e.personPaused,
		EndedBefore:         e.endedBefore,
		Ending:              e.end,
		Withdrawn:           e.withdrawn,
		DiskNoticed:         e.diskNoticed,
		DiskFull:            e.diskFull,
		DiskAllowance:       e.diskAllowance,
		RevivedAt:           e.revivedAt,
		Timed:               timed,
	}
}

// agentReport is the report the sidecar carries, or the zero report for a
// file written before runs recorded one - the behavior that build had.
func (sc sidecar) agentReport() agentstatus.Report {
	state, ok := agentstatus.ParseState(string(sc.AgentState))
	if !ok {
		return agentstatus.Report{}
	}
	return agentstatus.Report{State: state, Reason: sc.AgentReason, Tools: sc.AgentTools, UsageLimit: sc.AgentUsageLimit}
}

func (s *Scheduler) sidecarPath(run domain.RunID) string {
	return filepath.Join(s.cfg.StateDir, string(run)+".json")
}
func (s *Scheduler) terminalSidecarDir() string {
	return filepath.Join(s.cfg.StateDir, "terminals")
}

func (s *Scheduler) terminalSidecarPath(member domain.MemberID) string {
	return filepath.Join(s.terminalSidecarDir(), string(member)+".json")
}

func (s *Scheduler) writeTerminalSidecar(sc sidecar) error {
	if sc.TerminalMember == "" || filepath.Base(sc.TerminalMember) != sc.TerminalMember {
		return errors.New("scheduler: terminal sidecar requires a plain member")
	}
	dir := s.terminalSidecarDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("scheduler: create terminal sidecar dir: %w", err)
	}
	data, err := json.Marshal(sc)
	if err != nil {
		return fmt.Errorf("scheduler: encode terminal sidecar: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "."+sc.TerminalMember+"-*")
	if err != nil {
		return fmt.Errorf("scheduler: write terminal sidecar: %w", err)
	}
	_, werr := tmp.Write(data)
	if werr == nil {
		werr = tmp.Sync()
	}
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), s.terminalSidecarPath(domain.MemberID(sc.TerminalMember)))
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("scheduler: write terminal sidecar: %w", werr)
	}
	if err := fsyncDir(dir); err != nil {
		return err
	}
	return fsyncDir(s.cfg.StateDir)
}

func (s *Scheduler) readTerminalSidecar(member domain.MemberID) (sidecar, error) {
	data, err := os.ReadFile(s.terminalSidecarPath(member))
	if err != nil {
		return sidecar{}, err
	}
	var sc sidecar
	if err := json.Unmarshal(data, &sc); err != nil {
		return sidecar{}, fmt.Errorf("scheduler: decode terminal sidecar for %s: %w", member, err)
	}
	return sc, nil
}

func (s *Scheduler) removeTerminalSidecar(member domain.MemberID) {
	if err := os.Remove(s.terminalSidecarPath(member)); err != nil && !os.IsNotExist(err) {
		slog.Warn("scheduler: remove terminal sidecar failed", "member", member, "error", err)
		return
	}
	if err := fsyncDir(s.terminalSidecarDir()); err != nil && !os.IsNotExist(err) {
		slog.Warn("scheduler: fsync terminal sidecar dir failed", "member", member, "error", err)
	}
}

// writeSidecar writes atomically: temp file in the same directory, fsync,
// then rename.
func (s *Scheduler) writeSidecar(sc sidecar) error {
	sc.CleanupError = publicCleanupError(sc.CleanupError)
	data, err := json.Marshal(sc)
	if err != nil {
		return fmt.Errorf("scheduler: encode sidecar: %w", err)
	}
	tmp, err := os.CreateTemp(s.cfg.StateDir, "."+sc.RunID+"-*")
	if err != nil {
		return fmt.Errorf("scheduler: write sidecar: %w", err)
	}
	_, werr := tmp.Write(data)
	if werr == nil {
		werr = tmp.Sync()
	}
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), s.sidecarPath(domain.RunID(sc.RunID)))
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("scheduler: write sidecar: %w", werr)
	}
	return nil
}

func (s *Scheduler) readSidecar(run domain.RunID) (sidecar, error) {
	data, err := os.ReadFile(s.sidecarPath(run))
	if err != nil {
		return sidecar{}, err
	}
	var sc sidecar
	if err := json.Unmarshal(data, &sc); err != nil {
		return sidecar{}, fmt.Errorf("scheduler: decode sidecar for %s: %w", run, err)
	}
	sc.CleanupError = publicCleanupError(sc.CleanupError)
	return sc, nil
}

func (s *Scheduler) removeSidecar(run domain.RunID) {
	if err := os.Remove(s.sidecarPath(run)); err != nil && !os.IsNotExist(err) {
		slog.Warn("scheduler: remove sidecar failed", "run", run, "error", err)
	}
	s.releaseCoordination(run)
	s.removeSandboxFiles(run)
	s.dropKeptConversation(run)
}

// removeSandboxFiles removes what the server keeps for run's sandbox alone.
// The session's record, coordination directory and mail stay.
func (s *Scheduler) removeSandboxFiles(run domain.RunID) {
	s.removeScratch(string(run))
	s.removeScratch(string(run) + carriedScratchSuffix)
	if err := os.RemoveAll(s.vmStateDir(run, true)); err != nil {
		slog.Warn("scheduler: remove the carried state disk", "run", run, "error", err)
	}
	s.removeAccountConfig(run)
	if s.ompFront != nil {
		s.ompFront.Close(string(run))
	}
}

const stoppedByParentReason = "stopped by parent session "

// killedOutcome is the status a stopped run ends in: a child its parent
// stopped completed its part, anything else was abandoned.
func killedOutcome(by domain.RunID) domain.RunStatus {
	if by != "" {
		return domain.RunCompleted
	}
	return domain.RunAbandoned
}

func killedReason(by domain.RunID) string {
	if by != "" {
		return stoppedByParentReason + string(by)
	}
	return "killed"
}

// stopNoticeLocked names who stopped entry's run, or is empty while no stop was
// requested.
func (e *supervised) stopNoticeLocked() string {
	switch {
	case !e.killRequested:
		return ""
	case e.killBy != "":
		return "Stopped by its parent session " + string(e.killBy) + "."
	case e.killActor != "":
		return "Stopped by a person."
	}
	return "Stopped by the server."
}
