// Package domain defines the core Cloudfield objects - Workspace, Run, Member -
// and their shared enums. IDs are opaque strings the store assigns.
package domain

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type (
	WorkspaceID string
	RunID       string
	MemberID    string
)

// SetupPolicy is the script run before a command starts in the workspace
// environment.
type SetupPolicy struct {
	Script string `json:"script,omitempty"`
}

// EgressPolicy limits which hosts a workspace's runs reach. On applies to runs
// launched afterwards; Hosts applies at once to every run started with On set.
// A host is an exact name or "*." and a domain, which matches its subdomains.
// Hosts is nil until an admin edits the list, and egress.Defaults applies.
type EgressPolicy struct {
	On    bool     `json:"on,omitempty"`
	Hosts []string `json:"hosts"`
}

type WorkspaceEnvironment struct {
	Variables   map[string]string `json:"variables,omitempty"`
	SetupPolicy SetupPolicy       `json:"setup_policy,omitempty"`
	Egress      EgressPolicy      `json:"egress,omitzero"`
}

func (e WorkspaceEnvironment) Valid() bool {
	for name := range e.Variables {
		if name == "" || strings.ContainsAny(name, "=\x00") {
			return false
		}
	}
	return true
}

// RunStatus is the lifecycle state of a Run:
//
//	queued -> provisioning -> running <-> needs-attention -> completed -> (merged | abandoned)
//
// A run can also become failed or interrupted before it completes. Completed
// is excluded from active-run operations but remains closable until a final
// disposition is chosen. A terminal TUI run may still hold a paused container
// for relaunch.
type RunStatus string

const (
	RunQueued         RunStatus = "queued"
	RunProvisioning   RunStatus = "provisioning"
	RunRunning        RunStatus = "running"
	RunNeedsAttention RunStatus = "needs-attention"
	RunCompleted      RunStatus = "completed"
	RunMerged         RunStatus = "merged"
	RunAbandoned      RunStatus = "abandoned"
	RunFailed         RunStatus = "failed"
	RunInterrupted    RunStatus = "interrupted"
)

// AllRunStatuses lists every run status in lifecycle order; consumers such as
// the store's non-terminal query derive their status sets from it.
var AllRunStatuses = []RunStatus{
	RunQueued, RunProvisioning, RunRunning, RunNeedsAttention, RunCompleted,
	RunMerged, RunAbandoned, RunFailed, RunInterrupted,
}

func (s RunStatus) Terminal() bool {
	switch s {
	case RunCompleted, RunMerged, RunAbandoned, RunFailed, RunInterrupted:
		return true
	}
	return false
}

// Final reports whether the status is an immutable disposition.
func (s RunStatus) Final() bool {
	switch s {
	case RunMerged, RunAbandoned, RunFailed, RunInterrupted:
		return true
	}
	return false
}

// Archivable reports whether a run in this status may be hidden from the
// board: a Final disposition, or completed, which its owner accepted as done.
func (s RunStatus) Archivable() bool {
	return s.Final() || s == RunCompleted
}

func (s RunStatus) Valid() bool {
	return slices.Contains(AllRunStatuses, s)
}

// Live reports whether the run's agent is open: running or needs-attention.
// Only a live run has an activity.
func (s RunStatus) Live() bool {
	return s == RunRunning || s == RunNeedsAttention
}

// RunActivity is what a live run is doing, which the scheduler derives on
// every status change; empty on a run that is not live. Only needs-you is a
// request for a human.
type RunActivity string

const (
	ActivityWorking       RunActivity = "working"
	ActivityWaitingAgents RunActivity = "waiting-agents"
	ActivityWaitingCI     RunActivity = "waiting-ci"
	ActivityWaitingTools  RunActivity = "waiting-tools"
	ActivityWaiting       RunActivity = "waiting"
	ActivityNeedsYou      RunActivity = "needs-you"
	ActivityFinished      RunActivity = "finished"
	ActivityAnswered      RunActivity = "answered"
	ActivityFailed        RunActivity = "failed"
	ActivityDisconnected  RunActivity = "disconnected"
	// ActivityIdle is what rows and events written before waiting existed
	// carry; it means waiting.
	ActivityIdle RunActivity = "idle"
)

// MergeOrQueueIt ends the reason of a run stalled on a pull request that can
// merge and is not queued: what unsticks it is not a message to the agent.
const MergeOrQueueIt = ": merge or queue it"

// BehindTurnReasonPrefix starts, and InterruptOrWait ends, the reason of a
// run with a message behind a turn that shows no progress: what unsticks it
// is not a message, which would wait behind the same turn.
const (
	BehindTurnReasonPrefix = "Stalled: "
	InterruptOrWait        = ". Interrupt the turn, or wait for it."
)

// LegacyInterruptOrWait ended that reason, after WaitBrokenReasonPrefix, in
// earlier releases; a run stalled across an upgrade keeps it until the stall
// ends.
const LegacyInterruptOrWait = ": interrupt the turn, or wait for it"

// DecisionMailPrefix starts the key of mail a run gets from itself that
// carries a person's decision asking its agent to go on. No session chooses
// it: none can message itself.
const DecisionMailPrefix = "decision:"

// WaitNoticeLead starts the mail that tells a run its wait resolved.
const WaitNoticeLead = "Cloudfield: your wait "

// WaitNoticeRead starts that mail's second line, which says when Cloudfield
// took the reading it reports.
const WaitNoticeRead = "Read at "

// WaitNoticeHeld is the line of that mail after which it names the run's
// other conditions, each of which has readers of its own.
const WaitNoticeHeld = "Still held, and each wakes you by itself:"

// NeedsInputReasonPrefix starts the reason of a run that asked its owner a
// question.
const NeedsInputReasonPrefix = "needs input: "

// Quiet reports whether a live run in this activity and reason is doing
// nothing: it waits for anything, replied with nothing pending, or asked its
// owner a question. Working, failed, finished, disconnected and every other
// request for a human are not quiet.
func (a RunActivity) Quiet(reason string) bool {
	switch a {
	case ActivityWaiting, ActivityWaitingAgents, ActivityWaitingCI, ActivityWaitingTools, ActivityAnswered, ActivityIdle:
		return true
	case ActivityNeedsYou:
		return strings.HasPrefix(reason, NeedsInputReasonPrefix)
	}
	return false
}

// ShowsSummary reports whether a live run in this activity may show the
// summary of its agent's waiting or answered report as its reason: the
// agent's own text, which says nothing the server decided.
func (a RunActivity) ShowsSummary() bool {
	switch a {
	case ActivityWaitingAgents, ActivityWaitingCI, ActivityWaitingTools, ActivityAnswered:
		return true
	}
	return false
}

// ParkedOn reports whether r is parked on the stop whose reason Cloudfield
// wrote starting with prefix: a stop is read from the run's status and
// activity, never from words alone, since an agent's summary is the reason
// of a run in an activity that shows it.
func (r *Run) ParkedOn(prefix string) bool {
	return r.Status == RunNeedsAttention && !r.Activity.ShowsSummary() && strings.HasPrefix(r.Reason, prefix)
}

// InterruptedReason marks an Enhanced turn cut off by a lost connection.
// The run waits, but the interruption itself asks nothing of a member.
const InterruptedReason = "turn interrupted"

// These start the reasons of a needs-you run an error stopped: an Enhanced
// turn ended early, a usage limit Cloudfield does not resume from, or a
// wait whose wake was never delivered.
const (
	StoppedShortReasonPrefix = "turn ended: "
	UsageLimitReasonPrefix   = "Usage limit reached on "
	WaitBrokenReasonPrefix   = "wait broken: "
)

// TimerLoopReason is the reason of a needs-you run whose reports only set
// one timer after another (store.MaxTimerResets).
const TimerLoopReason = "This session has only re-set a timer 3 times"

// DiskLimitReasonPrefix starts the reason of a session a person must act on
// for its disk limit: its sandbox grew far past it and was paused, or an
// older server removed it at the limit.
const DiskLimitReasonPrefix = "disk limit: "

// AgentNotRunningReasonPrefix starts the reason of a Standard session whose
// terminal runs no agent: mail does not start one, only a person does.
const AgentNotRunningReasonPrefix = "agent not running: "

// These are the words the server gives for why a Standard session has no
// conversation open: AgentExited, before the exit code, or TerminalShell,
// alone or before "; " and one of the others, or one of the others alone.
// ConversationNoResume comes before the agent's name.
const (
	AgentExited            = "the agent exited with code "
	TerminalShell          = "the terminal runs a shell"
	ConversationUnrecorded = "no conversation was recorded"
	ConversationLost       = "the conversation was kept in this Isolated session's own copy of the home, which went with its sandbox"
	ConversationNoResume   = "Cloudfield has no resume command for "
	ConversationInvalidID  = "the recorded conversation id is not one a command takes"
	ConversationNewAsked   = "a new conversation was asked for"
)

// ConversationFromDisk comes before one of those words in the refusal of a
// retry whose session started from its disk with no conversation open.
const ConversationFromDisk = "the session started from its disk on the conversation it records: "

// TerminalProgramRuns ends the refusal to start a Standard session's agent
// while a program runs in its terminal, after the name that program set.
const TerminalProgramRuns = " runs in the agent's terminal, and starting the agent would end it; quit it there first"

// SandboxNotStartedReasonPrefix starts the reason of a session whose sandbox
// did not start: nothing starts one again until a person resumes it.
const SandboxNotStartedReasonPrefix = "sandbox did not start: "

// ResetFailed is in the error of a failed reset of a checkout's git
// settings after a confined sandbox, which names paths its agent chose.
const ResetFailed = "reset the git settings"

// BaseFromRun is the base source of a session whose base is another
// session's commit and branch: a subsession's, its parent's.
const BaseFromRun = "run"

// ProviderRefusedReasonPrefix starts the reason of a session whose last
// turns the model provider refused, before their number: mail starts no turn
// in it until a person starts a new conversation or changes its model.
const ProviderRefusedReasonPrefix = "The model provider refused "

// GuestStoppedReasonPrefix starts the reason of a session whose VM was
// stopped, its disks kept, because it could no longer start a program.
const GuestStoppedReasonPrefix = "VM stopped: "

// CarriedOnlyReasonPrefix starts the reason of a session that ran as a
// carried session and cannot start as one now: only a person starts it.
const CarriedOnlyReasonPrefix = "This session ran as a carried session before and can only run that way."

// CarriedParentReasonPrefix starts the start error of a subsession of a
// carried session that cannot start as one.
const CarriedParentReasonPrefix = "This session can only run as a carried session, as its parent does,"

// CarriedRefusal reports whether reason is a refused start of a session
// that can only run as a carried session, for its own or its parent's, as
// the start error or after SandboxNotStartedReasonPrefix.
func CarriedRefusal(reason string) bool {
	reason = strings.TrimPrefix(reason, SandboxNotStartedReasonPrefix)
	return strings.HasPrefix(reason, CarriedOnlyReasonPrefix) || strings.HasPrefix(reason, CarriedParentReasonPrefix)
}

// Stall names the fact that makes a live run stalled: nothing but a person
// moves it. Empty on a run that is not stalled.
type Stall string

const (
	// StallOwedWake: mail the run was to be woken by sat unread and no turn
	// started.
	StallOwedWake Stall = "owed-wake"
	// StallReadyNotQueued: the run waits for a pull request to merge that
	// GitHub says can merge and that nobody queued or merged.
	StallReadyNotQueued Stall = "ready-not-queued"
	// StallMessageBehindTurn: a message for the run has waited behind a
	// turn that shows no progress.
	StallMessageBehindTurn Stall = "message-behind-turn"
)

// RunReview is whether the run's owner has dealt with the success its agent
// reported: empty when no success awaits them.
type RunReview string

const (
	ReviewReady    RunReview = "ready"
	ReviewLater    RunReview = "later"
	ReviewAccepted RunReview = "accepted"
)

// BlockedReasonPrefix starts the reason of a run whose agent reported
// itself blocked.
const BlockedReasonPrefix = "blocked: "

// ReportedSuccessReason is the reason of a run its agent's success report
// completed, before any retention suffix. A live run in that standing has
// ActivityFinished instead.
const ReportedSuccessReason = "agent reported success"

// ReportedFailureReason is the reason of a run its agent's failure report
// parked or ended.
const ReportedFailureReason = "agent reported failure"

// WorkNotCapturedPrefix starts the error of a session whose stopped VM did
// not boot to commit its work, followed by the boot's own error.
const WorkNotCapturedPrefix = "work in the VM was not captured: "

// CaptureBootFailed is in the error of a close whose boot of the stopped VM
// to commit its work failed, before the session records it as its boot
// error.
const CaptureBootFailed = "boot the stopped VM to commit its work: "

// NeedsAttention is the one rule for whether a run needs a member, which
// push notifications, assistant follow notices, cloudfield sessions --needs-you and
// the dashboard's Needs you list share: a live run with an open human
// request, a disconnected agent, or a failure nobody has seen unless it is a
// subsession's (OutcomeHeld). A reported success is AwaitsReview, never this.
// A paused run never does.
func (r *Run) NeedsAttention(paused bool) bool {
	switch {
	case paused, !r.Status.Live():
		return false
	case r.Activity == ActivityNeedsYou:
		// Older servers marked a routine interruption as a human request.
		return r.Reason != InterruptedReason
	case r.Activity == ActivityDisconnected:
		return true
	}
	return !r.OutcomeHeld() && r.Activity == ActivityFailed && r.OutcomeUnseen
}

// AwaitsReview is the one rule for Finished: review the result: a success
// its agent reported that the owner has not marked complete, on a live
// finished run or a completed one, with no open subsession. It asks nothing
// of anyone, so it is never NeedsAttention. A paused run, or a subsession
// (OutcomeHeld), never does.
func (r *Run) AwaitsReview(paused bool) bool {
	return r.OpenSubsessions == 0 && r.reportedForReview(paused)
}

// WaitsForSubsessions reports whether a success that would be AwaitsReview
// waits for its open subsessions to end first.
func (r *Run) WaitsForSubsessions(paused bool) bool {
	return r.OpenSubsessions > 0 && r.reportedForReview(paused)
}

func (r *Run) reportedForReview(paused bool) bool {
	if paused || r.OutcomeHeld() || r.Review != ReviewReady && r.Review != ReviewLater {
		return false
	}
	return r.Status == RunCompleted || r.Status.Live() && r.Activity == ActivityFinished
}

// SuccessStands reports whether the run is live and rests on a success
// its agent reported that nobody accepted or withdrew, whether it waits for
// subsessions, has a request open or is an attached subsession itself. A
// live run has a review only while it does.
func (r *Run) SuccessStands() bool {
	return r.Status.Live() && (r.Review == ReviewReady || r.Review == ReviewLater)
}

// ReviewSince is when the run's success last became one to review: when
// it was reported, or when its last open subsession ended after that.
func (r *Run) ReviewSince() *time.Time {
	if r.ReviewChangedAt != nil && r.SubsessionsEndedAt != nil && r.SubsessionsEndedAt.After(*r.ReviewChangedAt) {
		return r.SubsessionsEndedAt
	}
	return r.ReviewChangedAt
}

// OutcomeHeld reports whether the run's reported outcome is for its parent
// agent only, never a person: it is an attached subsession. A detached one
// is a session of its own. Requests a subsession makes of a person are
// never held.
func (r *Run) OutcomeHeld() bool {
	return r.ParentRunID != "" && !r.Detached
}

// NeedKey identifies the standing the run is in: its status, state and
// reason, and when it entered them. Opening the run keeps it, so a need is
// announced once. Each success ready for review is its own standing, so one
// reported again after a later, or back once its last open subsession
// ended, is announced again.
func (r *Run) NeedKey() string {
	changed := ""
	if r.StatusChangedAt != nil {
		changed = strconv.FormatInt(r.StatusChangedAt.UnixNano(), 10)
	}
	if at := r.ReviewSince(); r.Review == ReviewReady && at != nil {
		changed += "|" + strconv.FormatInt(at.UnixNano(), 10)
	}
	return string(r.Status) + "|" + string(r.Activity) + "|" + r.Reason + "|" + changed
}

// StatusSince is when the run entered its status as a person reads its
// age: for a session held for its owner and not started since, when a
// start of it was first held, while each held start moves StatusChangedAt
// and so NeedKey.
func (r *Run) StatusSince() *time.Time {
	if held := r.HeldSince(); held != nil {
		return held
	}
	return r.StatusChangedAt
}

// HeldSince is when a start of the run was first held for its owner, for a
// run still held, needing attention as a held start leaves it, and not
// started since; nil otherwise.
func (r *Run) HeldSince() *time.Time {
	if r.Status == RunNeedsAttention && r.HeldForOwnerAt != nil && (r.StartedAt == nil || r.StartedAt.Before(*r.HeldForOwnerAt)) {
		return r.HeldForOwnerAt
	}
	return nil
}

// BranchSource is who named a session's branch. Until one did, the name
// is provisional and the session's agent may rename it.
type BranchSource string

const (
	BranchByAgent BranchSource = "agent"
	// BranchFallback is the server's name: the one it gave at the end of
	// the first turn, or the one the branch had when something outside the
	// server took it, such as a member's pull or a push, or when its
	// session ended.
	BranchFallback BranchSource = "fallback"
	// BranchLaunch is the name a person gave at launch, final from the
	// start.
	BranchLaunch BranchSource = "launch"
)

// LaunchMode is how the agent process is hosted inside a run.
type LaunchMode string

const (
	// LaunchTUI runs the agent's native TUI in a persistent server-side PTY.
	LaunchTUI LaunchMode = "tui"
	// LaunchHeadless runs the agent in its structured output mode.
	LaunchHeadless LaunchMode = "headless"
	// LaunchACP is "enhanced": the agent speaks the Agent Client Protocol.
	LaunchACP LaunchMode = "acp"
)

func (m LaunchMode) Valid() bool {
	return m == LaunchTUI || m == LaunchHeadless || m == LaunchACP
}

// Interactive reports whether a run in mode m is long-lived: it outlives
// the agent's turn, can be closed, retained and reopened, and can be woken
// by mail.
func (m LaunchMode) Interactive() bool {
	return m == LaunchTUI || m == LaunchACP
}

// Reopened is the mode an ended session of mode m reopens in: a Background
// session takes no further turn of its own, so it reopens in a terminal.
func (m LaunchMode) Reopened() LaunchMode {
	if m == LaunchHeadless {
		return LaunchTUI
	}
	return m
}

// ValidModel reports whether model can reach an agent CLI as one argument.
// Empty is valid and keeps the agent's default.
func ValidModel(model string) error {
	bad := len(model) > 128 || strings.HasPrefix(model, "-") || strings.ContainsFunc(model, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
	if !bad {
		return nil
	}
	return fmt.Errorf("model %q must be a single argument: no whitespace or control characters, not starting with \"-\", at most 128 bytes", model)
}

// Permission is how much a run's agent may change beyond its own checkout.
// Every tier runs the agent as an unprivileged user.
type Permission string

const (
	// PermissionRoot lets sudo run as root without asking.
	PermissionRoot Permission = "root"
	// PermissionDefault asks a person before each sudo command.
	PermissionDefault Permission = "default"
	// PermissionIsolated keeps every write outside the checkout to the run:
	// no sudo, a throwaway copy of the home, egress to the agent's own hosts.
	PermissionIsolated Permission = "isolated"
)

// ParsePermission accepts the three tiers; empty is PermissionDefault.
func ParsePermission(s string) (Permission, error) {
	switch p := Permission(s); p {
	case "":
		return PermissionDefault, nil
	case PermissionRoot, PermissionDefault, PermissionIsolated:
		return p, nil
	}
	return "", fmt.Errorf("permission %q is not root, default or isolated", s)
}

// ValidEffort reports whether effort can reach an agent CLI as one argument.
// Empty is valid and keeps the agent's default.
func ValidEffort(effort string) error {
	bad := len(effort) > 32 || strings.HasPrefix(effort, "-") || strings.ContainsFunc(effort, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
	if !bad {
		return nil
	}
	return fmt.Errorf("effort %q must be a single argument: no whitespace or control characters, not starting with \"-\", at most 32 bytes", effort)
}

// HelpersOff is why a subsession takes a VM of its own on a server that
// runs none beside its session: the one reason such a server does not log.
const HelpersOff = "helpers beside a session are off on this server"

// LaunchOptions carries launch controls that are not part of the strict
// Launch seam. Model is the run's agent model and Effort its effort or
// thinking level; empty keeps the agent's default. CachedBase pins a retry to the exact accepted mirror commit
// returned by a prior base-capture failure.
type LaunchOptions struct {
	Limits     RunLimits
	Model      string
	Effort     string
	Permission Permission
	CachedBase string
	// RequestedAccount is the account named in the launch request.
	RequestedAccount MemberID
	// AccountLogin is the added login of the account the run spends; empty
	// for its default login.
	AccountLogin LoginID
	// NamedLogin distinguishes a one-session choice, including "default",
	// from a login selected automatically or inherited from a parent.
	NamedLogin bool
	// LoginOwner may see the usage behind a refusal, even over a direct
	// tailnet SSH connection with no registered device.
	LoginOwner bool
	Fallback   AccountFallback
	// Admitted is called once the run's row is durable and a Kill of the run
	// stops its provisioning, before any provisioning work. A launcher that
	// holds an admission lock releases it here; a replayed or refused launch
	// never calls it.
	Admitted func()
	// Created is called with the run's ID once its row is durable, before
	// Admitted; a replayed or refused launch never calls it.
	Created         func(RunID)
	ExtraWorkspaces []WorkspaceID
	// PermissionPrompts is a person's choice for the session's permission
	// requests, made from PermissionPromptsClient (a domain.AutoAllowClient
	// value); empty follows the member's setting.
	PermissionPrompts       PermissionPrompts
	PermissionPromptsClient string
	// ReservedRunID creates the run under an ID minted beforehand.
	ReservedRunID RunID
	// PromptParent supplies the attached parent whose prompt choice a child inherits at launch.
	PromptParent RunID
	// HelperHost, when set, is the session beside which the launch runs, as
	// a helper in that session's VM, instead of in a VM of its own.
	HelperHost RunID
	// Retry marks a launch tried again unasked after the server had no
	// room for it: it reclaims no disk, and its refusals are counted apart
	// from first attempts.
	Retry bool
	// FromCommit starts the checkout at this commit of the workspace repo,
	// recorded with FromBranch, instead of capturing the workspace base.
	FromCommit string
	FromBranch string
	// Base starts the checkout at a workspace base captured earlier, for a
	// launch that waited for room, and Intent creates the session with
	// that launch intent, ReservedRunID, marked started in one transaction.
	Base   *LaunchBase
	Intent bool
	// Reclaim, when set, lets a Retry free disk as a launch somebody asked
	// for does, and is called when it goes to free some.
	Reclaim func()
	// Queue refuses the launch without an admission of its own while
	// launches wait for room, so it waits behind them.
	Queue bool
	// Unattended says no person waits for the launch, as a helper's start,
	// and AskedAt is when a launch that waited was first asked for: a free
	// awake session goes to a person's start first, then the oldest.
	Unattended bool
	AskedAt    time.Time
	// Machine pins the session to the joined machine of that ID, or to
	// this server as "server"; empty lets the server pick.
	Machine string
	// LinearIssueURL is recorded on the run as its Linear issue.
	LinearIssueURL string
	// Branch is the name a person gave the session's branch; empty lets
	// the server name it.
	Branch string
	// Scheduled marks a launch a template's schedule fired, which says
	// nothing of the member being at work.
	Scheduled bool
}

// RunLimits caps one run's container. A zero field is unset: the run
// follows the next level down, a per-run override then the server limit
// then the server's automatic value.
type RunLimits struct {
	CPUs        float64
	MemoryBytes int64
	Pids        int64
}

// AccountFallback accepts legacy launch options so callers can reject a
// nonempty order. Disabled has no effect: a launch stays on one login.
type AccountFallback struct {
	Disabled bool
	Order    []MemberID
}

// Role is a member's role on the server. A super admin reaches every
// workspace; everyone else reaches the workspaces they own or were granted.
type Role string

const (
	RoleViewer       Role = "viewer"
	RoleCollaborator Role = "collaborator"
	RoleAdmin        Role = "admin"
	RoleSuperAdmin   Role = "super_admin"
)

func (r Role) Valid() bool {
	return r == RoleViewer || r == RoleCollaborator || r == RoleAdmin || r == RoleSuperAdmin
}

// Admin reports whether r may own and administer workspaces.
func (r Role) Admin() bool { return r == RoleAdmin || r == RoleSuperAdmin }

// Workspace is a repo checkout, its server-owned environment definition,
// and the shared context every run against it inherits: runs, costs,
// approvals, templates, and the event feed are all workspace-scoped.
type Workspace struct {
	ID          WorkspaceID
	Name        string
	Environment WorkspaceEnvironment
	BaseBranch  string
	// SteerOthers "" lets any collaborator message, steer or kill any run;
	// SteerOthersAdminsOnly restricts that to the run's owner and admins.
	SteerOthers string
	// Origin is the upstream git URL run checkouts push to; "" when the
	// workspace has none, in which case a checkout keeps the origin its
	// clone made.
	Origin string
	// OwnerID is the admin or super admin who owns the workspace and
	// administers it.
	OwnerID MemberID
	// Questions lets its sessions ask their owners questions that wait
	// in a list instead of stopping them; off by default.
	Questions bool
	// Knowledge lets its sessions reach the knowledge methods; off, the
	// old brief, by default (docs/knowledge.md).
	Knowledge bool
	// BranchPrefix starts the names Cloudfield gives its sessions'
	// branches; "" names them at the top level.
	BranchPrefix string
	// Icon is the version of its GitHub owner's picture, "" without one.
	Icon      string
	CreatedAt time.Time
}

// WorkspaceAccess is the workspaces a member owns and was granted.
type WorkspaceAccess struct {
	Owned   map[WorkspaceID]bool
	Granted map[WorkspaceID]bool
}

// WorkspaceGrant lets a member into a workspace they do not own.
type WorkspaceGrant struct {
	WorkspaceID WorkspaceID
	MemberID    MemberID
	// GrantedBy is the member who granted it; empty for grants the
	// upgrade to workspace-scoped access created.
	GrantedBy MemberID
	CreatedAt time.Time
}

type MirrorAuth string

const (
	// MirrorAuthPublic fetches a public HTTPS source without credentials.
	MirrorAuthPublic MirrorAuth = "public"
	// MirrorAuthDeployKey fetches with an operator-provided deploy key.
	MirrorAuthDeployKey MirrorAuth = "deploy-key"
	// MirrorAuthGitHub reads the bound member's native GitHub credential on demand.
	MirrorAuthGitHub MirrorAuth = "github"
)

func (a MirrorAuth) Valid() bool {
	return a == MirrorAuthPublic || a == MirrorAuthDeployKey || a == MirrorAuthGitHub
}

type MirrorStatus string

const (
	MirrorStatusPending       MirrorStatus = "pending"
	MirrorStatusRefreshing    MirrorStatus = "refreshing"
	MirrorStatusDisabling     MirrorStatus = "disabling"
	MirrorStatusReady         MirrorStatus = "ready"
	MirrorStatusAuthFailed    MirrorStatus = "auth-failed"
	MirrorStatusOffline       MirrorStatus = "offline"
	MirrorStatusSourceMissing MirrorStatus = "source-missing"
	MirrorStatusRewritten     MirrorStatus = "rewritten"
	MirrorStatusDiverged      MirrorStatus = "diverged"
	MirrorStatusError         MirrorStatus = "error"
)

var AllMirrorStatuses = []MirrorStatus{
	MirrorStatusPending,
	MirrorStatusRefreshing,
	MirrorStatusDisabling,
	MirrorStatusReady,
	MirrorStatusAuthFailed,
	MirrorStatusOffline,
	MirrorStatusSourceMissing,
	MirrorStatusRewritten,
	MirrorStatusDiverged,
	MirrorStatusError,
}

func (s MirrorStatus) Valid() bool {
	return slices.Contains(AllMirrorStatuses, s)
}

// WorkspaceMirror is the server-owned configuration and refresh state for a
// workspace's upstream source. A missing row means the workspace is local-only.
//
// Credentials are never part of this model. GitHub bindings identify the
// authorizing member and numeric account, not a token or shared member home.
type WorkspaceMirror struct {
	WorkspaceID    WorkspaceID
	SourceURL      string
	SourceIdentity string
	Branch         string
	Auth           MirrorAuth
	GitHubMemberID MemberID
	GitHubUserID   int64
	Generation     int64
	Status         MirrorStatus
	ObservedCommit string
	AcceptedCommit string
	KeyFingerprint string
	LastError      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	LastAttemptAt  time.Time
	LastSuccessAt  time.Time
}

// Valid checks storage-level shapes only. Git object and ref rules are
// duplicated here rather than importing the git engine package.
func (m WorkspaceMirror) Valid() bool {
	return m.WorkspaceID != "" &&
		ValidMirrorSourceURL(m.SourceURL) &&
		ValidMirrorSourceIdentity(m.SourceIdentity) &&
		ValidMirrorBranch(m.Branch) &&
		m.Auth.Valid() &&
		((m.Auth == MirrorAuthGitHub && m.GitHubMemberID != "" && m.GitHubUserID > 0 && ValidGitHubMirrorSourceURL(m.SourceURL)) ||
			(m.Auth != MirrorAuthGitHub && m.GitHubMemberID == "" && m.GitHubUserID == 0)) &&
		m.Generation > 0 &&
		m.Status.Valid() &&
		ValidMirrorSHA(m.ObservedCommit) &&
		ValidMirrorSHA(m.AcceptedCommit) &&
		ValidMirrorFingerprint(m.KeyFingerprint)
}

// ValidMirrorSourceURL accepts HTTPS and SSH remotes, including Git's
// scp-like form.
func ValidMirrorSourceURL(url string) bool {
	if url == "" || strings.TrimSpace(url) != url || strings.ContainsAny(url, "\x00\r\n\t ") || strings.HasPrefix(url, "-") {
		return false
	}
	return strings.HasPrefix(url, "https://") ||
		strings.HasPrefix(url, "ssh://") ||
		scpLikeOrigin.MatchString(url)
}

var githubMirrorSource = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_.-]+\.git$`)

// ValidGitHubMirrorSourceURL accepts only canonical, credential-free GitHub
// HTTPS repository URLs. It deliberately rejects normalization and escaping.
func ValidGitHubMirrorSourceURL(raw string) bool {
	if len(raw) > 2048 || !githubMirrorSource.MatchString(raw) {
		return false
	}
	repo := strings.TrimSuffix(raw[strings.LastIndexByte(raw, '/')+1:], ".git")
	return repo != "" && repo != "." && repo != ".."
}

func ValidMirrorSourceIdentity(identity string) bool {
	return identity != "" && strings.TrimSpace(identity) == identity &&
		!strings.ContainsAny(identity, "\x00\r\n\t ")
}

// ValidMirrorBranch reports whether branch is a valid Git ref component.
func ValidMirrorBranch(branch string) bool {
	if branch == "" || strings.TrimSpace(branch) != branch ||
		strings.ContainsAny(branch, "\x00\r\n\t ~^:?*[\\") ||
		strings.Contains(branch, "..") || strings.Contains(branch, "@{") ||
		strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "/") ||
		strings.HasSuffix(branch, "/") || strings.HasPrefix(branch, ".") ||
		strings.HasSuffix(branch, ".") {
		return false
	}
	return true
}

// MirrorAdoptCommand is the CLI step an admin runs to adopt a pending
// mirror revision after checking it against the upstream.
func MirrorAdoptCommand(workspace WorkspaceID, generation int64, commit string) string {
	return fmt.Sprintf("cloudfield workspace mirror adopt --workspace %s --generation %d --commit %s --yes", workspace, generation, commit)
}

// ValidMirrorSHA accepts empty or a full SHA-1 or SHA-256 object ID.
func ValidMirrorSHA(sha string) bool {
	if sha == "" {
		return true
	}
	if len(sha) != 40 && len(sha) != 64 {
		return false
	}
	for _, r := range sha {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') &&
			(r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}

// ValidMirrorFingerprint reports whether fingerprint is empty or an SSH
// SHA-256 fingerprint.
func ValidMirrorFingerprint(fingerprint string) bool {
	if fingerprint == "" || !strings.HasPrefix(fingerprint, "SHA256:") {
		return fingerprint == ""
	}
	if len(fingerprint) <= len("SHA256:") {
		return false
	}
	for _, r := range fingerprint[len("SHA256:"):] {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') &&
			(r < '0' || r > '9') && r != '+' && r != '/' && r != '=' {
			return false
		}
	}
	return true
}

const DefaultBaseBranch = "main"

// DefaultBranchPrefix is Workspace.BranchPrefix in a workspace that never set it.
const DefaultBranchPrefix = "cloudfield/"

// SteerOthersAdminsOnly is the restrictive Workspace.SteerOthers value.
// The empty string is the permissive default.
const SteerOthersAdminsOnly = "admins_only"

func ValidSteerOthers(v string) bool {
	return v == "" || v == SteerOthersAdminsOnly
}

// originPrefixes are the URL schemes a workspace origin may use, plus the
// absolute-path form for a local upstream.
var originPrefixes = []string{"https://", "http://", "ssh://", "git://", "/"}

// scpLikeOrigin matches git's scp-like remote form (user@host:path).
var scpLikeOrigin = regexp.MustCompile(`^[A-Za-z0-9._-]+@[^:/\s]+:`)

// ValidOrigin accepts "" (clears the origin). Otherwise the value reaches git
// as a remote URL, so it must be one line and must not start with "-", which
// git would read as an option.
func ValidOrigin(url string) bool {
	if url == "" {
		return true
	}
	if len(url) > 1024 || strings.HasPrefix(url, "-") {
		return false
	}
	if strings.ContainsFunc(url, func(r rune) bool {
		return unicode.IsSpace(r) || isGitControl(r)
	}) {
		return false
	}
	for _, prefix := range originPrefixes {
		if strings.HasPrefix(url, prefix) {
			return true
		}
	}
	return scpLikeOrigin.MatchString(url)
}

// MachineOriginAllowed excludes addresses that may carry credentials from
// a joined machine's checkout record. The conventional git SSH user is OK.
func MachineOriginAllowed(origin string) bool {
	if origin == "" {
		return true
	}
	address := strings.TrimPrefix(strings.TrimPrefix(origin, "ssh://"), "git@")
	return ValidOrigin(origin) && OriginForNote(address) != ""
}

// NormalizeOrigin rewrites a github.com SSH origin to its https form, since a
// run authenticates to github.com over https only. Other hosts are left
// unchanged: only github.com's https form is known to be the same repository.
func NormalizeOrigin(origin string) string {
	var authority, path string
	if rest, ok := strings.CutPrefix(origin, "ssh://"); ok {
		var found bool
		if authority, path, found = strings.Cut(rest, "/"); !found {
			return origin
		}
	} else if scpLikeOrigin.MatchString(origin) {
		authority, path, _ = strings.Cut(origin, ":")
	} else {
		return origin
	}
	if _, host, ok := strings.Cut(authority, "@"); ok {
		authority = host
	}
	if strings.TrimSuffix(authority, ":22") != "github.com" {
		return origin
	}
	return "https://github.com/" + strings.TrimPrefix(path, "/")
}

// OriginForNote returns origin when it is safe to show in a note every reader
// of the workspace sees, and "" when it may hold a credential. Userinfo
// (https://user:token@host, a token given as the ssh or scp-like user), a
// query and a fragment can each carry one, so an origin with any of "@", "?"
// or "#" is not shown at all. A token mistyped into the host or path with
// none of those is not caught.
func OriginForNote(origin string) string {
	if strings.ContainsAny(origin, "@?#") {
		return ""
	}
	return origin
}

// Member is a person. Identity is the SSH public key, the tailnet login
// resolved via Tailscale WhoIs, or both - either may be empty, never both.
// The color is the stable attribution color used everywhere in the UI.
type Member struct {
	ID          MemberID
	DisplayName string
	// PublicKey is the member's SSH public key in authorized_keys format;
	// empty for tailnet-only members.
	PublicKey string
	// TailnetLogin is the login tailscaled's WhoIs reports, bound by a
	// release that let tailnet logins join; empty for most members.
	TailnetLogin string
	// Pending marks a member a tailnet login registered in a release that
	// let one join, whom nobody admitted: they authenticate but every
	// operation except server.info is denied until a GitHub account linked
	// to them signs in.
	Pending bool
	// Color is the member's #rrggbb color, readable on both themes, so a
	// client that knows no other shows it on either; the light theme and
	// the terminal use it. ColorDark is a brighter one for the dark theme.
	// The server draws both, each apart from everyone else's, unless the
	// member chose one (ColorChosen), which holds on both.
	Color       string
	ColorDark   string
	ColorChosen bool
	// Picture is the version of the member's GitHub picture, "" without
	// one.
	Picture string
	Role    Role
	// Access is the workspaces the member owns and was granted. GetMember
	// loads it with the role, so a check sees both as they are now.
	Access WorkspaceAccess `json:"-"`
	// GitName and GitEmail are the identity commits made for this member
	// are authored as. Empty falls back to GitIdentity's defaults.
	GitName   string
	GitEmail  string
	Image     string `json:"image,omitempty"`
	CreatedAt time.Time
}

type GitIdentity struct {
	Name  string
	Email string
}

// fallbackGitEmailDomain addresses a member who has set no git email. It
// resolves nowhere on purpose: an unmapped address is honest about the
// commit crediting no upstream account.
const fallbackGitEmailDomain = "@cloudfield.local"

// GitIdentity validates every half rather than trusting the row: a display
// name comes unchecked from the SSH username, and angle brackets in it would
// put a second address inside "Name <email>", which git and GitHub resolve to
// the first one they see. Crediting nobody beats crediting the wrong account.
func (m *Member) GitIdentity() GitIdentity {
	id := GitIdentity{Name: string(m.ID), Email: string(m.ID) + fallbackGitEmailDomain}
	switch {
	case ValidGitName(m.GitName):
		id.Name = m.GitName
	case ValidGitName(m.DisplayName):
		id.Name = m.DisplayName
	}
	if ValidGitEmail(m.GitEmail) {
		id.Email = m.GitEmail
	}
	return id
}

func (g GitIdentity) String() string { return g.Name + " <" + g.Email + ">" }

func (g GitIdentity) Trailer() string { return "Co-authored-by: " + g.String() }

// ValidGitName reports whether name is usable as a git author name: no
// angle brackets, which would put a second address in the "Name <email>"
// form, no control character, which would break the trailer's single
// line, and no surrounding space, which git strips anyway.
func ValidGitName(name string) bool {
	if name == "" || strings.TrimSpace(name) != name {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return r == '<' || r == '>' || isGitControl(r)
	})
}

// ValidGitEmail reports whether email is usable as a git author address:
// one @ with something either side, and nothing that would break the
// "Name <email>" form or its line.
func ValidGitEmail(email string) bool {
	at := strings.IndexByte(email, '@')
	if at <= 0 || at == len(email)-1 || strings.Count(email, "@") != 1 {
		return false
	}
	return !strings.ContainsFunc(email, func(r rune) bool {
		return r == '<' || r == '>' || r == ' ' || isGitControl(r)
	})
}

// isGitControl reports whether r is a control character. Git's own author
// parsing stops at a line break, and the rest would render as escape
// bytes in every log and trailer that carries the name.
func isGitControl(r rune) bool { return r < 0x20 || r == 0x7f }

// GitHubConnection is the outcome of connecting a member's environment to
// github.com: the account gh is logged in as, the public half of the
// commit signing key kept in that member's environment home, and its
// SHA256 fingerprint as GitHub shows it.
type GitHubConnection struct {
	Login       string
	SigningKey  string
	Fingerprint string
}

// GitHubCLIStatus is what the member's environment terminal answers about
// its own gh.
type GitHubCLIStatus string

const (
	// GitHubCLIOK: gh is there and can answer the login check.
	GitHubCLIOK GitHubCLIStatus = "ok"
	// GitHubCLIMissing: nothing named gh on PATH.
	GitHubCLIMissing GitHubCLIStatus = "missing"
	// GitHubCLIBroken: gh is on PATH but would not run.
	GitHubCLIBroken GitHubCLIStatus = "broken"
	// GitHubCLIOutdated: gh ran and is older than the login check needs.
	GitHubCLIOutdated GitHubCLIStatus = "outdated"
)

// GitHubCLI is the gh in one member's environment terminal, and what has to
// happen when it cannot do the login.
type GitHubCLI struct {
	Status GitHubCLIStatus
	// Version is empty when gh did not run, or printed a version line this
	// cannot read.
	Version string
	// Minimum is the oldest gh the login check can read.
	Minimum string
	// Detail is what gh, or the container that could not run it, printed.
	Detail string
	// Image is what the terminal container runs and SavedImage the member's
	// saved one; they differ while a container outlives its intended image.
	Image      string
	SavedImage string
	// Path is where gh resolved, filled only when that is a file inside the
	// member's own environment home. Such a file comes first on PATH and
	// outlives every image, so no image remedy can reach it.
	Path string
	// Remedy is the command this member runs; AdminRemedy is what a server
	// admin has to run first when the server's standard image is the one
	// without a usable gh. Both are empty while gh is fine.
	Remedy      string
	AdminRemedy string
}

// Terminal is the persistent per-member environment container.
type Terminal struct {
	Member      MemberID
	ContainerID string
	Image       string
	StartedAt   time.Time
}

type TerminalStatus struct {
	Running    bool
	Image      string
	SavedImage string
	StartedAt  time.Time
	Tabs       []string
	// Container is the container the terminal runs or keeps, empty for
	// none: a reset or restart that replaces it changes it.
	Container string
	// Generation changes whenever the environment is opened, stopped,
	// saved or reset.
	Generation string
}

// Run is one agent execution: a task, an isolated worktree and branch, a
// container, and a PTY transcript, owned by one member within one
// workspace.
type Run struct {
	ID          RunID
	WorkspaceID WorkspaceID
	// MemberID is the owning member (transferable via handoff).
	MemberID MemberID
	// AccountMemberID owns the vendor login used by this run. Preserve it
	// independently of MemberID across handoffs and on historical runs.
	AccountMemberID MemberID
	// RequestedAccountMemberID records a historical request for a different account.
	RequestedAccountMemberID MemberID
	// AccountLogin is the added login of AccountMemberID the run spends;
	// empty for their default login. AccountLoginPerUse: that login is
	// billed per use, decided when the run's account is set.
	AccountLogin       LoginID
	AccountLoginPerUse bool
	Fallback           AccountFallback
	// HomeMemberID is whose home the container mounts: the launcher. A
	// handoff changes MemberID, never this. Empty on rows created before
	// account shares were narrowed.
	HomeMemberID MemberID
	// AdoptionNeeded is set by every handoff, a hand-back to the launcher
	// included, and cleared when the owner adopts the session in person:
	// until then no grant reaches it.
	AdoptionNeeded bool
	// Task is the prompt the agent was launched with.
	Task string
	// Title is the latest terminal or ACP session title reported by the agent;
	// before that, the first line of a taskless enhanced run's first prompt.
	Title   string
	Harness string
	Mode    LaunchMode
	// Model is the agent's model for this run and Effort its effort or
	// thinking level; empty keeps the agent's default. RefusedModel is the
	// model the run asked for and the agent refused, and ModelError why.
	Model        string
	RefusedModel string
	ModelError   string
	Effort       string
	Permission   Permission
	// PromptPolicy records the launch choice for Cloudfield's ACP tool approvals.
	// Empty keeps the behavior of older sessions and custom agents.
	PromptPolicy PermissionPrompts
	// ACP is true when the server drives the agent over the Agent Client
	// Protocol: every LaunchACP run, and a LaunchHeadless run whose agent
	// serves ACP. Such a run has a session item log.
	ACP    bool
	Status RunStatus
	// Reason is the last run.status reason, sanitized like the event
	// payload; empty when the last transition carried no reason.
	Reason   string
	Activity RunActivity
	// StatusSeq increases on every change of status, reason or activity.
	StatusSeq int64
	// StatusChangedSeq is the StatusSeq at which the run entered its
	// current status, or its current reason while it needs attention; 0
	// until its first such change since it was created or claimed, or since
	// the column existed. A report made at a lower StatusSeq is moved past.
	StatusChangedSeq int64
	// Branch is the session's branch in its workspace's repository: a name
	// under cloudfield/, or cloudfield/run-<slug>-<id> for sessions created
	// before the rename and in a workspace with a branch named cloudfield,
	// or the name a person gave at launch.
	Branch string
	// BranchSource is who named Branch.
	BranchSource BranchSource
	// WorkingBranch is the checkout's local name when it differs from the
	// session's backup branch. HEAD means detached, never a push target.
	WorkingBranch string
	StartPR       *BranchPR
	// LastCommit is the most recently published commit on the run branch.
	LastCommit   string
	LastCommitAt time.Time
	// Worktree is the server-side path of the run's git worktree.
	Worktree string
	Extras   []RunRepo
	// Protected restricts messaging, steering and killing this run to its
	// owner and admins, regardless of the workspace's SteerOthers setting.
	Protected bool
	// ArchivedAt is when this run was hidden from the board; nil means it
	// is not archived. Only an Archivable run can be archived. Archiving does
	// not schedule deletion.
	ArchivedAt *time.Time
	// Spare is a session made ahead of a launch, hidden from every member until a launch claims it.
	Spare bool
	// Machine names the machine the session's VM is on; empty is this
	// server. It is written when the session is created and never changed.
	Machine string
	// ChosenMachine is the joined machine the launch gave the session to;
	// empty is this server, for ever. It is stored with the session's row.
	// It changes only once that machine is gone (store.MoveRunMachine), or
	// to this server when the machine never took the session
	// (store.ReturnRunToServer).
	ChosenMachine HostID
	// VMGeneration grows each time the session's VM is created anew.
	VMGeneration int64
	// OutcomeUnseen is true while a run an agent's report finished
	// (completed or failed) has not been opened by its owner. Any later
	// status change clears it.
	OutcomeUnseen bool
	// FinishUnopened is true while no member has opened the run since it
	// finished: reached a terminal status, or was parked by an agent's
	// reported outcome. A member who closes or kills a run has opened it.
	// A same-status relabel keeps it.
	FinishUnopened bool
	// Review is whether the owner dealt with the success the agent reported;
	// ReviewChangedAt is when it last changed, nil while it never has.
	Review          RunReview
	ReviewChangedAt *time.Time
	CreatedAt       time.Time
	// StartedAt is when the run entered running; nil while queued or
	// provisioning.
	StartedAt *time.Time
	// FinishedAt is when the run reached a terminal status; nil until then.
	FinishedAt *time.Time
	// SandboxReleasedAt is when the run's sandbox was found gone; nil while
	// it has one or is starting one. An ended run from before the column
	// reads nil too.
	SandboxReleasedAt *time.Time
	// HeldForOwnerAt is when the current hold of the run for its owner
	// began: the first start held since the run last ran; nil while none
	// was.
	HeldForOwnerAt *time.Time
	// HeldReason is the carry reason code of the last start of the run held
	// for its owner; empty while none was, or for a row held before it was
	// recorded.
	HeldReason string
	// LastUsedAt is when a person last used the run, as the server last
	// stored it; nil until its first write. An open run unused for long
	// enough gives up its sandbox.
	LastUsedAt *time.Time
	// StatusChangedAt is when the run entered its current status, or its
	// current reason while it needs attention. A same-status relabel of a
	// terminal run leaves it alone. Nil on rows written before it existed.
	StatusChangedAt *time.Time
	// UnansweredQuestions is the number of non-denied, non-cancelled room
	// questions to the run's owner (asked by anyone else) without a
	// correlated reply. It is populated by run snapshot reads and is zero
	// for newly-created runs.
	UnansweredQuestions int
	// UnackedMessages is how much agent mail addressed to the run it has not
	// acknowledged, populated by run snapshot reads.
	UnackedMessages int
	// OldestUnackedAt is when the oldest of that mail was sent; nil when
	// there is none.
	OldestUnackedAt *time.Time
	// Lineage is read-only snapshot metadata: ParentRunID is the run that
	// started this child run and RootRunID the top of its tree. Detached
	// children keep both.
	ParentRunID  RunID
	RootRunID    RunID
	ChildPurpose string
	Detached     bool
	// OpenSubsessions counts the run's attached subsessions that have not
	// ended, and SubsessionsEndedAt is the latest end of one; both are read
	// with the run, never stored.
	OpenSubsessions    int
	SubsessionsEndedAt *time.Time
	// Children is the run's own child-run setting, ChildrenOn or
	// ChildrenOff, or "" to follow the owner's. It counts only while
	// ChildrenSetBy still owns the run.
	Children      string
	ChildrenSetBy MemberID
	// LinearIssueURL is the canonical URL of the Linear issue the run works
	// on, or empty.
	LinearIssueURL string
	// Limits override the server's run limits for this run; a zero field
	// follows them.
	Limits RunLimits
	// ProfileSnapshotID is the agent-profile snapshot pinned at provisioning;
	// empty means unpinned.
	ProfileSnapshotID ProfileSnapshotID
	// Via is the connector client, such as ChatGPT, the run was launched
	// through; empty for every other launch.
	Via string
	// InPerson is set on a run being launched by its member in person
	// (WithInPerson); it is not stored.
	InPerson bool `json:"-"`
	// PinnedMachine is set on a run whose launch named its machine; it is
	// not stored.
	PinnedMachine bool `json:"-"`
	// HarnessSessionID is the agent's own session id, which a driver records
	// so a reopened run can resume the same conversation. Empty until a
	// driver records one.
	HarnessSessionID string
	// BaseCommit is the commit SHA recorded for the workspace base at the
	// last base check. Empty means no base commit has been observed.
	BaseCommit string
	BaseBranch string
	// BaseSource is the source identity used to obtain BaseCommit.
	BaseSource string
	// BaseCheckedAt is when the base provenance was checked. The zero value
	// means that no base check has been recorded.
	BaseCheckedAt time.Time
}

var agentSessionID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// ValidAgentSessionID reports whether id can be stored as a run's
// HarnessSessionID. An agent reports it from inside its container, and a mode
// switch puts it on the agent's command line.
func ValidAgentSessionID(id string) bool {
	return agentSessionID.MatchString(id)
}

type viaKey struct{}

// WithVia marks ctx as a call a connector client, such as ChatGPT, made:
// the runs it launches and the room messages it posts record client.
func WithVia(ctx context.Context, client string) context.Context {
	return context.WithValue(ctx, viaKey{}, client)
}

// ViaFrom is the connector client WithVia put on ctx, empty for none.
func ViaFrom(ctx context.Context) string {
	via, _ := ctx.Value(viaKey{}).(string)
	return via
}

type inPersonKey struct{}

// WithInPerson marks ctx as a launch its member makes in person, at a
// device of theirs: not a connector, the Assistant, a schedule or a
// waiting launch's later try.
func WithInPerson(ctx context.Context) context.Context {
	return context.WithValue(ctx, inPersonKey{}, true)
}

// WithInPersonAs marks ctx as WithInPerson does when in is set, and as a
// launch not made in person otherwise, whatever ctx said before.
func WithInPersonAs(ctx context.Context, in bool) context.Context {
	return context.WithValue(ctx, inPersonKey{}, in)
}

// InPersonFrom reports whether WithInPerson marked ctx.
func InPersonFrom(ctx context.Context) bool {
	in, _ := ctx.Value(inPersonKey{}).(bool)
	return in
}

// ViaAgentMail is the Via of the room message the server writes to show a
// member in control the wake it owes their session's agent for unread mail.
// No connector client posts under it.
const ViaAgentMail = "agent mail"

type wakeApprovedKey struct{}

// WithWakeApproved marks ctx as the member in control of a session asking
// for the mail wake held for them to be typed now.
func WithWakeApproved(ctx context.Context) context.Context {
	return context.WithValue(ctx, wakeApprovedKey{}, true)
}

// WakeApproved reports whether WithWakeApproved marked ctx.
func WakeApproved(ctx context.Context) bool {
	approved, _ := ctx.Value(wakeApprovedKey{}).(bool)
	return approved
}

type steerOnlyKey struct{}

// WithSteerOnly marks ctx as a wake for mail that starts no turn: it joins
// a turn in flight, or fails with ErrPromptNotSent.
func WithSteerOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, steerOnlyKey{}, true)
}

// SteerOnly reports whether WithSteerOnly marked ctx.
func SteerOnly(ctx context.Context) bool {
	only, _ := ctx.Value(steerOnlyKey{}).(bool)
	return only
}

type wakeShownKey struct{}

// WithWakeShown marks ctx as typing a held mail wake that the member in
// control of the session was shown and did not ask for.
func WithWakeShown(ctx context.Context) context.Context {
	return context.WithValue(ctx, wakeShownKey{}, true)
}

// WakeShown reports whether WithWakeShown marked ctx.
func WakeShown(ctx context.Context) bool {
	shown, _ := ctx.Value(wakeShownKey{}).(bool)
	return shown
}

// ErrWakeHeld means a typed wake wrote nothing because its terminal cannot
// take the line now. The wake stays owed and a later try may type it.
var ErrWakeHeld = errors.New("typed wake held")

// ErrWakeDraft is the ErrWakeHeld of a terminal whose member in control
// typed and has not pressed Enter since: the line would be submitted with
// what they left in the agent's input box.
var ErrWakeDraft = fmt.Errorf("%w: the terminal may have text that was not sent; send it with Enter and the line is typed after that", ErrWakeHeld)

// AgentMailReason is why a session with a held mail wake needs its member
// in control, on every surface.
const AgentMailReason = "The agent has unread mail. Cloudfield will type a line telling it to read its inbox."

// AccountMember returns the member whose agent account backs the run.
func (r *Run) AccountMember() MemberID {
	if r.AccountMemberID != "" {
		return r.AccountMemberID
	}
	return r.MemberID
}

// Account is the login the run spends.
func (r *Run) Account() Account {
	return Account{Member: r.AccountMember(), Login: r.AccountLogin}
}

// HomeMember returns whose persistent home the run's container mounts.
func (r *Run) HomeMember() MemberID {
	if r.HomeMemberID != "" {
		return r.HomeMemberID
	}
	return r.AccountMember()
}

// ServerBusy is what a scheduled self-update waits for. Paused runs do not
// hold an update back - a frozen container survives a restart - but are still
// reported so an admin sees why a "running" run is ignored.
type ServerBusy struct {
	// Unknown reports that the server could not tell what it was doing -
	// a failed store read. It is never idle: an unknown answer must not be
	// the one that decides to restart.
	Unknown bool
	Runs    int
	Paused  int
	// Starting is the launches, wakes and reopens that have not finished,
	// from admission, before a session exists, until its agent has
	// started: a restart cuts each, where a started session carries on.
	Starting int
	// Shells is live interactive terminal attaches; a restart would drop each.
	Shells int
}

func (b ServerBusy) Idle() bool {
	return !b.Unknown && b.Runs == 0 && b.Shells == 0 && b.Starting == 0
}

type RunRepo struct {
	WorkspaceID   WorkspaceID
	Name          string
	Path          string
	Branch        string
	WorkingBranch string
	BaseBranch    string
	BaseCommit    string
	Worktree      string
	Key           RunID
}

const PrimaryRepoPath = "/workspace"

// CarriedGitHost is the reserved host a confined sandbox reaches its git
// endpoint at; a checkout's origin there is
// http://git.cloudfield.internal/<workspace>.git.
const CarriedGitHost = "git.cloudfield.internal"

// CarriedOrigin reports whether origin is a checkout origin at
// CarriedGitHost.
func CarriedOrigin(origin string) bool {
	return strings.HasPrefix(origin, "http://"+CarriedGitHost+"/")
}

const ExtraReposRoot = "/repos"

// RepoKey is the checkout key of the position-th extra repository (1-based) of run.
// Run IDs hold a single dash, so a key never collides with one.
func RepoKey(run RunID, position int) RunID {
	return RunID(fmt.Sprintf("%s-r%d", run, position))
}

func ParentRun(key RunID) (RunID, bool) {
	i := strings.LastIndex(string(key), "-r")
	if i < 0 || strings.Count(string(key), "-") < 2 || i+2 == len(key) {
		return key, false
	}
	for _, c := range key[i+2:] {
		if c < '0' || c > '9' {
			return key, false
		}
	}
	return key[:i], true
}

func RepoDirName(name string) string {
	dir := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			return r
		}
		return '-'
	}, name)
	if dir = strings.Trim(dir, ".-"); dir == "" {
		return "repo"
	}
	return dir
}

// ExtraWorkspaces are the workspaces of the run's extra repos.
func (r *Run) ExtraWorkspaces() []WorkspaceID {
	out := make([]WorkspaceID, 0, len(r.Extras))
	for _, repo := range r.Extras {
		out = append(out, repo.WorkspaceID)
	}
	return out
}

func (r *Run) ExtraRepo(workspace WorkspaceID) (RunRepo, bool) {
	for _, repo := range r.Extras {
		if repo.WorkspaceID == workspace {
			return repo, true
		}
	}
	return RunRepo{}, false
}
