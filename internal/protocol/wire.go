package protocol

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/linear"
)

// Interruption describes the last unexpected stop. Evidence is untrusted
// guest text. ConsoleUntil concerns the most recent dead VM, which may
// predate this interruption if only the agent stopped.
type Interruption struct {
	At           string `json:"at"`
	Reason       string `json:"reason"`
	Evidence     string `json:"evidence,omitempty"`
	ConsoleUntil string `json:"console_until,omitempty"`
}

// RunConsoleResult is the session owner's retained VM console tail.
type RunConsoleResult struct {
	Text string `json:"text"`
}

// Run is the wire form of a run. Times are RFC3339; server-side host paths
// never appear on the wire. Paused comes from the scheduler, never from the
// stored run.
type Run struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	MemberID    string `json:"member_id"`
	// AccountMemberID's vendor login backs the run; MemberID remains the
	// owner and actor.
	AccountMemberID string `json:"account_member_id"`
	// AccountLogin is the added login of the account the run spends, and
	// AccountLoginName its name; both empty for the default login.
	AccountLogin     string `json:"account_login,omitempty"`
	AccountLoginName string `json:"account_login_name,omitempty"`
	// AccountLoginPerUse: the login is billed per use, not by a
	// subscription's windows: a Console login, or a default login kept as
	// an API key or a Console profile by a member who added logins.
	AccountLoginPerUse bool   `json:"account_login_per_use,omitempty"`
	Task               string `json:"task"`
	// TaskBytes is set on a run.list row whose Task is only the first
	// RunListTaskBytes of the task: the task's whole length. run.get
	// returns the whole task.
	TaskBytes int `json:"task_bytes,omitempty"`
	// Subsessions is set on a run.list row with finished subsessions.
	Subsessions *RunSubsessions `json:"subsessions,omitempty"`
	// Machine is the joined machine the session is on, absent for a session
	// on this server.
	Machine *RunMachine `json:"machine,omitempty"`
	Title   string      `json:"title,omitempty"`
	// TitleRedacted marks a Title a carried session's agent set that the
	// reader does not read: Title is then "<owner name>'s carried session".
	TitleRedacted bool   `json:"title_redacted,omitempty"`
	Harness       string `json:"harness"`
	Mode          string `json:"mode"`
	Model         string `json:"model,omitempty"`
	// RefusedModel is the model the run asked for and the agent refused,
	// ModelError why; Model is then the one the session runs on, empty for
	// the agent's default.
	RefusedModel string `json:"refused_model,omitempty"`
	ModelError   string `json:"model_error,omitempty"`
	Effort       string `json:"effort,omitempty"`
	Permission   string `json:"permission"`
	// PromptPolicy is the launch-time permission setting, independent
	// of changes to live Enhanced approvals.
	PromptPolicy string `json:"prompt_policy,omitempty"`
	// AutoAllow is set while the session's agent permission requests are
	// answered without a person. LaunchedBy is the member who launched the
	// session, whose own setting can cover it while they still own it.
	// AutoAllowOff is "session" or "parent" while that session's own "off"
	// keeps this one asking whatever its owner's setting is.
	// AutoAllowLostBy is the member whose choice the server turned off
	// because they may no longer steer the session, while that off is
	// the session's own.
	AutoAllow       *AutoAllow `json:"auto_allow,omitempty"`
	AutoAllowOff    string     `json:"auto_allow_off,omitempty"`
	AutoAllowLostBy string     `json:"auto_allow_lost_by,omitempty"`
	LaunchedBy      string     `json:"launched_by,omitempty"`
	// Via is the connector client, such as ChatGPT, the run was launched
	// through.
	Via    string `json:"via,omitempty"`
	ACP    bool   `json:"acp,omitempty"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	// ReasonRedacted marks a Reason the session wrote in a carried tree the
	// reader is outside of: Reason is then the line that says who reads it.
	// TaskRedacted marks Task and ChildPurpose the same way, as its parent
	// session wrote them.
	ReasonRedacted bool `json:"reason_redacted,omitempty"`
	TaskRedacted   bool `json:"task_redacted,omitempty"`
	// Activity is the live run's state on the wire; see domain.RunActivity.
	Activity  string `json:"state,omitempty"`
	StatusSeq int64  `json:"status_seq"`
	// Cause comes from the scheduler: what chose Activity, as in the
	// run.status event.
	Cause string `json:"cause,omitempty"`
	// Stalled comes from the scheduler too: the fact that makes a session
	// stalled (domain.Stall), empty when it is not.
	Stalled string `json:"stalled,omitempty"`
	// Warning comes from the scheduler too: what an Enhanced session could
	// not record for a member to see, shown beside Reason.
	Warning string `json:"warning,omitempty"`
	// LastInterruption is set by run.get only, never run.list.
	LastInterruption *Interruption `json:"last_interruption,omitempty"`
	// Wait comes from the scheduler too: the evidence behind a reported wait
	// the run shows, judged from the conditions the agent named.
	Wait *domain.RunWait `json:"wait,omitempty"`
	// Liveness comes from the scheduler for a live or provisioning Enhanced
	// run only.
	Liveness *RunLiveness `json:"liveness,omitempty"`
	// TurnStartedAt is when the turn the live run's agent is in started;
	// absent while it is in none.
	TurnStartedAt *string `json:"turn_started_at,omitempty"`
	// RequestedAccountMemberID is the account the launcher asked for, set
	// only when its usage was exhausted and the run launched on
	// AccountMemberID instead.
	RequestedAccountMemberID string `json:"requested_account_member_id,omitempty"`
	// FallbackAccountMemberIDs and NoFallback are the run's fallback policy,
	// as on RunLaunchParams.
	FallbackAccountMemberIDs []string `json:"fallback_account_member_ids,omitempty"`
	NoFallback               bool     `json:"no_fallback,omitempty"`
	// Paused has no omitempty: absence must keep meaning "gateway too old
	// to know", never "not paused", or clients cannot seed pause state.
	Paused bool `json:"paused"`
	// ResumeWaiting is set while a person's Resume of the run waits for an
	// awake session, which run.pause stops.
	ResumeWaiting bool `json:"resume_waiting,omitempty"`
	// AsleepSince is when idleness stopped the live session's container, or
	// saved its VM, set while it sleeps; AsleepSaved while the VM keeps
	// every process, AsleepInMemory while it keeps them in memory, not yet
	// saved to disk, Waking while a wake starts it and WakingSince when
	// that wake began, WakeError is the last wake's failure and
	// WakeErrorSince when the wakes that failed without a break began.
	AsleepSince    *string `json:"asleep_since,omitempty"`
	AsleepSaved    bool    `json:"asleep_saved,omitempty"`
	AsleepInMemory bool    `json:"asleep_in_memory,omitempty"`
	Waking         bool    `json:"waking,omitempty"`
	WakingSince    *string `json:"waking_since,omitempty"`
	WakeError      string  `json:"wake_error,omitempty"`
	WakeErrorSince *string `json:"wake_error_since,omitempty"`
	// ConversationError is why the session's conversation is not open.
	// While it is set the sandbox has no conversation open, and
	// run.conversation opens one. An Enhanced session's agent did not
	// restore it: retry restores it, new starts another. A Standard
	// session's terminal runs a shell and not the agent: retry and
	// run.resume start the agent on the conversation the session records,
	// which ConversationResumable says Cloudfield can do, and new starts
	// it on a new one.
	ConversationError     string `json:"conversation_error,omitempty"`
	ConversationResumable bool   `json:"conversation_resumable,omitempty"`
	// Sandbox comes from the scheduler; absent from a server without
	// FeatureSandbox.
	Sandbox *RunSandbox `json:"sandbox,omitempty"`
	// PublishRefusals are the branches Cloudfield has not published, apart
	// from Reason, of a session that has ended or whose sandbox is none or
	// ending.
	PublishRefusals []PublishRefusal `json:"publish_refusals,omitempty"`
	// CheckoutRefused is an open session's diff that a refusal of its
	// checkout's objects stopped, which its owner's Needs you lists.
	CheckoutRefused *RunCheckoutRefused `json:"checkout_refused,omitempty"`
	// Carry is set for the session's owner only, while
	// assistant-carry-answers is on.
	Carry *RunCarryState `json:"carry,omitempty"`
	// ControllerMemberID holds the run's control lease; empty means nobody
	// does. No omitempty, so absence still means a gateway too old to say.
	ControllerMemberID string `json:"controller_member_id"`
	// LastControllerMemberID is the latest member to hold that lease, the
	// current holder included. The server keeps it in memory, so it is
	// absent until someone takes control after a restart.
	LastControllerMemberID string `json:"last_controller_member_id,omitempty"`
	Switching              string `json:"switching,omitempty"`
	// Always a list, including [].
	PendingInputs []domain.RunInputRequest `json:"pending_inputs"`
	// WaitConditions are the run's latest coord.report until conditions,
	// live or ended, on run.get and run.list.
	WaitConditions []WaitCondition `json:"wait_conditions,omitempty"`
	Branch         string          `json:"branch"`
	WorkingBranch  string          `json:"working_branch,omitempty"`
	StartPR        *BranchPR       `json:"start_pr,omitempty"`
	// BranchSource is who named Branch: agent, fallback, or launch for a
	// person at launch; empty while the name is provisional.
	BranchSource string `json:"branch_source,omitempty"`
	// BranchRedacted marks a branch of a carried session that the reader
	// does not read: Branch and each repo's branch are then empty.
	BranchRedacted bool    `json:"branch_redacted,omitempty"`
	LastCommit     string  `json:"last_commit,omitempty"`
	LastCommitAt   *string `json:"last_commit_at,omitempty"`
	Protected      bool    `json:"protected,omitempty"`
	ArchivedAt     *string `json:"archived_at,omitempty"`
	// run.seen clears OutcomeUnseen for the owner and FinishUnopened for
	// any member.
	OutcomeUnseen   bool    `json:"outcome_unseen,omitempty"`
	FinishUnopened  bool    `json:"finish_unopened,omitempty"`
	Review          string  `json:"review,omitempty"`
	ReviewChangedAt *string `json:"review_changed_at,omitempty"`
	CreatedAt       string  `json:"created_at"`
	StartedAt       *string `json:"started_at"`
	FinishedAt      *string `json:"finished_at"`
	// StatusChangedAt is domain.Run.StatusSince.
	StatusChangedAt *string `json:"status_changed_at,omitempty"`
	// NeedsYouSince is when the oldest request the run still waits on a
	// person for opened. A request that opens during a running turn does
	// not move status_changed_at.
	NeedsYouSince     *string `json:"needs_you_since,omitempty"`
	ProfileSnapshotID string  `json:"profile_snapshot_id,omitempty"`
	// Always present, including zero; web clients keep it optional for older
	// gateways.
	UnansweredQuestions int     `json:"unanswered_questions"`
	UnackedMessages     int     `json:"unacked_messages"`
	OldestUnackedAt     *string `json:"oldest_unacked_at,omitempty"`
	// ParentRunID is the run that started this one; RootRunID is the top
	// of its tree.
	ParentRunID  string `json:"parent_run_id,omitempty"`
	RootRunID    string `json:"root_run_id,omitempty"`
	ChildPurpose string `json:"child_purpose,omitempty"`
	Detached     bool   `json:"detached,omitempty"`
	// OpenSubsessions is domain.Run.OpenSubsessions: a reported success
	// waits for them before it reads Finished: review.
	OpenSubsessions int `json:"open_subsessions,omitempty"`
	// Children is the run's own child-run setting: "", "on" or "off".
	Children string `json:"children,omitempty"`
	// LinearIssue is the identifier, such as ENG-123, of the Linear issue
	// the run works on; LinearIssueURL is its canonical URL.
	LinearIssue    string `json:"linear_issue,omitempty"`
	LinearIssueURL string `json:"linear_issue_url,omitempty"`
	// Immutable base provenance captured at launch.
	BaseCommit    string  `json:"base_commit,omitempty"`
	BaseBranch    string  `json:"base_branch,omitempty"`
	BaseSource    string  `json:"base_source,omitempty"`
	BaseCheckedAt *string `json:"base_checked_at,omitempty"`
	// Repos are checkouts; their workspace_id is what the per-run methods take as repo, and empty repo is the primary.
	Repos []RunRepo `json:"repos,omitempty"`
}

// RunLiveness is where a live Enhanced run's turn is: its phase (see
// domain.TurnPhase), when its agent last made progress, when its agent
// connection opened, and whether that connection is open, closed or unknown.
type RunLiveness struct {
	Phase          string  `json:"phase,omitempty"`
	LastProgressAt *string `json:"last_progress_at,omitempty"`
	ConnectedAt    *string `json:"connected_at,omitempty"`
	Transport      string  `json:"transport"`
}

func RunLivenessFromDomain(l domain.RunLiveness) *RunLiveness {
	out := &RunLiveness{Phase: string(l.Phase), Transport: l.Transport}
	if !l.LastProgress.IsZero() {
		at := l.LastProgress.UTC().Format(time.RFC3339Nano)
		out.LastProgressAt = &at
	}
	if !l.Since.IsZero() {
		at := l.Since.UTC().Format(time.RFC3339Nano)
		out.ConnectedAt = &at
	}
	return out
}

type RunRepo struct {
	WorkspaceID   string `json:"workspace_id"`
	Name          string `json:"name"`
	Path          string `json:"path"`
	Branch        string `json:"branch"`
	WorkingBranch string `json:"working_branch,omitempty"`
	BaseBranch    string `json:"base_branch,omitempty"`
	Primary       bool   `json:"primary"`
}

func RunRepos(r *domain.Run, primaryName string) []RunRepo {
	if len(r.Extras) == 0 {
		return nil
	}
	repos := make([]RunRepo, 0, 1+len(r.Extras))
	repos = append(repos, RunRepo{
		WorkspaceID: string(r.WorkspaceID), Name: primaryName, Path: domain.PrimaryRepoPath, Branch: r.Branch, WorkingBranch: r.WorkingBranch, BaseBranch: r.BaseBranch, Primary: true,
	})
	for _, extra := range r.Extras {
		repos = append(repos, RunRepo{WorkspaceID: string(extra.WorkspaceID), Name: extra.Name, Path: extra.Path, Branch: extra.Branch, WorkingBranch: extra.WorkingBranch, BaseBranch: extra.BaseBranch})
	}
	return repos
}

// MirrorFailure lets a caller retry a failed base capture with the exact
// accepted commit returned by the mirror, or adopt a pending generation's
// observed commit with AdoptCommand.
type MirrorFailure struct {
	Kind           string `json:"kind"`
	AcceptedCommit string `json:"accepted_commit,omitempty"`
	BaseCommit     string `json:"base_commit,omitempty"`
	ObservedCommit string `json:"observed_commit,omitempty"`
	AdoptCommand   string `json:"adopt_command,omitempty"`
	Source         string `json:"source,omitempty"`
	Branch         string `json:"branch,omitempty"`
}

// Workspace is the wire form of a workspace; image, env, and setup script
// stay server-side.
type Workspace struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	BaseBranch  string `json:"base_branch"`
	SteerOthers string `json:"steer_others,omitempty"`
	// Origin is the upstream git URL run checkouts push to.
	Origin string `json:"origin,omitempty"`
	// OwnerMemberID is the admin who owns and administers the workspace.
	OwnerMemberID string `json:"owner_member_id,omitempty"`
	// Questions is whether its sessions may ask their owners questions.
	// Always sent: a client tells a server without the setting by its
	// absence.
	Questions bool `json:"questions"`
	// Knowledge is the knowledge switch (docs/knowledge.md), sent only when
	// on until Release 1 of the knowledge layer is switched on.
	Knowledge bool `json:"knowledge,omitempty"`
	// BranchPrefix starts the branch names Cloudfield gives the workspace's
	// new sessions; "" names them at the top level. Absent from a server
	// without the setting.
	BranchPrefix *string `json:"branch_prefix,omitempty"`
	// Role is the role the caller acts with in this workspace: admin,
	// collaborator or viewer.
	Role string `json:"role,omitempty"`
	// Icon is the version of the workspace's icon, its GitHub owner's
	// picture, which workspace.icon serves; absent without one.
	Icon      string `json:"icon,omitempty"`
	CreatedAt string `json:"created_at"`
}

// Member is the wire form of a member. Pending appears only on a member a
// tailnet login left pending, whom nobody admitted.
type Member struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	// Color is the member's color, readable on both themes, and the light
	// theme's and the terminal's; ColorDark is a brighter one for the dark
	// theme. An older server sends no ColorDark and shows Color on both.
	// ColorChosen marks a color the member picked; otherwise the server
	// draws it.
	Color       string `json:"color"`
	ColorDark   string `json:"color_dark,omitempty"`
	ColorChosen bool   `json:"color_chosen,omitempty"`
	// Picture is the version of the member's GitHub picture, which
	// member.picture serves; absent without one.
	Picture string `json:"picture,omitempty"`
	Role    string `json:"role"`
	// Empty means the fallback identity applies.
	GitName  string `json:"git_name,omitempty"`
	GitEmail string `json:"git_email,omitempty"`
	Pending  bool   `json:"pending,omitempty"`
}

// Event is the wire envelope streamed on the events subsystem. Payload is
// the raw JSON of the corresponding internal/events payload struct.
type Event struct {
	ID          string          `json:"id"`
	Seq         uint64          `json:"seq"`
	Time        string          `json:"time"`
	WorkspaceID string          `json:"workspace_id"`
	RunID       string          `json:"run_id"`
	ActorID     string          `json:"actor_id"`
	Type        string          `json:"type"`
	Payload     json.RawMessage `json:"payload"`
}

func rfc3339(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func rfc3339Ptr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := rfc3339(*t)
	return &s
}
func rfc3339ValuePtr(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	s := rfc3339(t)
	return &s
}

// PublishRefusal is a branch Cloudfield has not published, of a session that
// has ended or whose sandbox is none or ending. Outcome is refused,
// branch-moved, branch-deleted, commit-failed, publish-failed or
// checkout-kept; Error is git's error for a failed commit or publish, and
// what keeps the checkout for checkout-kept. Size, at least that many bytes
// unless Whole, and Bound describe a refusal; Command raises the bound
// enough for it, with "<bytes>" when Size is a lower bound. Note is the
// whole of it in words, as the session's timeline gives it. Retry says
// run.republish tries it again; otherwise RetryReason says why not. Kept
// says the server keeps the branch's checkout: run.resume takes it up, and
// run.discard deletes it.
type PublishRefusal struct {
	Branch      string `json:"branch"`
	Outcome     string `json:"outcome"`
	Head        string `json:"head"`
	Size        int64  `json:"size"`
	Whole       bool   `json:"whole"`
	Bound       int64  `json:"bound"`
	Command     string `json:"command,omitempty"`
	Error       string `json:"error,omitempty"`
	Note        string `json:"note"`
	Retry       bool   `json:"retry"`
	RetryReason string `json:"retry_reason,omitempty"`
	Kept        bool   `json:"kept,omitempty"`
}

// RunCheckoutRefused is when a refusal of a session's checkout began to
// stop its diff (RFC 3339), the server's error, and what a session VM
// reported, which is the session's own words.
type RunCheckoutRefused struct {
	Since    string `json:"since"`
	Error    string `json:"error"`
	Reported string `json:"reported,omitempty"`
}

// RunRepublishTimeout bounds the try of one run.republish: a failed
// commit's commit and publish, then each other branch's publish.
const RunRepublishTimeout = 5 * time.Minute

// RunRepublishResult is what run.republish left unpublished: none once
// every branch is published.
type RunRepublishResult struct {
	PublishRefusals []PublishRefusal `json:"publish_refusals"`
}

func RunFromDomain(r *domain.Run) Run {
	return Run{
		ID:                  string(r.ID),
		WorkspaceID:         string(r.WorkspaceID),
		MemberID:            string(r.MemberID),
		LaunchedBy:          string(r.HomeMemberID),
		AccountMemberID:     string(r.AccountMember()),
		Task:                r.Task,
		Title:               r.Title,
		Harness:             r.Harness,
		Mode:                string(r.Mode),
		Model:               r.Model,
		RefusedModel:        r.RefusedModel,
		ModelError:          r.ModelError,
		Effort:              r.Effort,
		Permission:          string(r.Permission),
		PromptPolicy:        string(r.PromptPolicy),
		Via:                 r.Via,
		ACP:                 r.ACP,
		Status:              string(r.Status),
		Reason:              r.Reason,
		Activity:            string(r.Activity),
		StatusSeq:           r.StatusSeq,
		PendingInputs:       []domain.RunInputRequest{},
		Branch:              r.Branch,
		BranchSource:        string(r.BranchSource),
		WorkingBranch:       r.WorkingBranch,
		StartPR:             r.StartPR,
		LastCommit:          r.LastCommit,
		LastCommitAt:        rfc3339ValuePtr(r.LastCommitAt),
		Protected:           r.Protected,
		ArchivedAt:          rfc3339Ptr(r.ArchivedAt),
		OutcomeUnseen:       r.OutcomeUnseen,
		FinishUnopened:      r.FinishUnopened,
		Review:              string(r.Review),
		ReviewChangedAt:     rfc3339Ptr(r.ReviewChangedAt),
		CreatedAt:           rfc3339(r.CreatedAt),
		StartedAt:           rfc3339Ptr(r.StartedAt),
		FinishedAt:          rfc3339Ptr(r.FinishedAt),
		StatusChangedAt:     rfc3339Ptr(r.StatusSince()),
		ProfileSnapshotID:   string(r.ProfileSnapshotID),
		UnansweredQuestions: r.UnansweredQuestions,
		UnackedMessages:     r.UnackedMessages,
		OldestUnackedAt:     rfc3339Ptr(r.OldestUnackedAt),
		ParentRunID:         string(r.ParentRunID),
		RootRunID:           string(r.RootRunID),
		ChildPurpose:        r.ChildPurpose,
		Detached:            r.Detached,
		OpenSubsessions:     r.OpenSubsessions,
		Children:            r.Children,
		LinearIssue:         linearIssue(r.LinearIssueURL),
		LinearIssueURL:      r.LinearIssueURL,
		BaseCommit:          r.BaseCommit,
		BaseBranch:          r.BaseBranch,
		BaseSource:          r.BaseSource,
		BaseCheckedAt:       rfc3339ValuePtr(r.BaseCheckedAt),

		RequestedAccountMemberID: string(r.RequestedAccountMemberID),
		AccountLogin:             string(r.AccountLogin),
		AccountLoginPerUse:       r.AccountLoginPerUse,
		FallbackAccountMemberIDs: FallbackIDs(r.Fallback),
		NoFallback:               r.Fallback.Disabled,
	}
}

// linearIssue is the identifier of a stored issue URL; empty for none.
func linearIssue(url string) string {
	id, _, _ := linear.ParseIssueURL(url)
	return id
}

// FallbackIDs is policy's order as member ids; nil when automatic.
func FallbackIDs(policy domain.AccountFallback) []string {
	var out []string
	for _, id := range policy.Order {
		out = append(out, string(id))
	}
	return out
}

func WorkspaceFromDomain(w *domain.Workspace) Workspace {
	return Workspace{
		ID:            string(w.ID),
		Name:          w.Name,
		BaseBranch:    w.BaseBranch,
		SteerOthers:   w.SteerOthers,
		Origin:        w.Origin,
		OwnerMemberID: string(w.OwnerID),
		Questions:     w.Questions,
		Knowledge:     w.Knowledge,
		BranchPrefix:  &w.BranchPrefix,
		Icon:          w.Icon,
		CreatedAt:     rfc3339(w.CreatedAt),
	}
}

func MemberFromDomain(m *domain.Member) Member {
	return Member{
		ID:          string(m.ID),
		DisplayName: m.DisplayName,
		Color:       m.Color,
		ColorDark:   m.ColorDark,
		ColorChosen: m.ColorChosen,
		Picture:     m.Picture,
		Role:        string(m.Role),
		GitName:     m.GitName,
		GitEmail:    m.GitEmail,
		Pending:     m.Pending,
	}
}

// ServerInfoResult is the result of server.info; Member is the caller.
type ServerInfoResult struct {
	ServerVersion   string `json:"server_version"`
	ProtocolVersion string `json:"protocol_version"`
	Time            string `json:"time"`
	Member          Member `json:"member"`
	// MagicDNS name discovered once at startup; empty off a tailnet.
	TailnetHostname string `json:"tailnet_hostname,omitempty"`
	// TailnetAddr is the SSH listener at the MagicDNS name, host:port,
	// while it listens on the tailnet: the direct route a link records and
	// tries before the edge.
	TailnetAddr string `json:"tailnet_addr,omitempty"`
	// Whether the server resolves tailnet identities (WhoIs) for keyless auth.
	TailnetIdentityAuth bool `json:"tailnet_identity_auth,omitempty"`
	// TailnetDashboardError is why the dashboard web-port asks for is not
	// serving on the tailnet; empty while it serves and when web-port is 0.
	TailnetDashboardError string `json:"tailnet_dashboard_error,omitempty"`
	// DashboardURL is the tailnet dashboard's base URL, without a trailing
	// slash, while it serves; empty otherwise.
	DashboardURL string `json:"dashboard_url,omitempty"`
	// MinClientVersion is the oldest client release the server serves:
	// its own release, any `git describe` tail removed.
	MinClientVersion string `json:"min_client_version"`
	// Build and Hotfix are the server release's signed build numbers, and
	// MinClientBuild and MinClientHotfix the oldest client build it serves:
	// the same. All are 0 on a release from before channels. A client
	// with a build is gated by build when the server has one, else by
	// version.
	Build           int      `json:"build,omitempty"`
	Hotfix          int      `json:"hotfix,omitempty"`
	MinClientBuild  int      `json:"min_client_build,omitempty"`
	MinClientHotfix int      `json:"min_client_hotfix,omitempty"`
	Features        []string `json:"features,omitempty"`
	// StagingGitUnconfined is set when git-view is off: the git that stages
	// session checkouts runs outside a view.
	StagingGitUnconfined bool `json:"staging_git_unconfined,omitempty"`
	// CarryAnswersNote is CarryAnswersNoRules while assistant-carry-answers
	// is set but does not take effect: the server checks no Ask me first
	// rules.
	CarryAnswersNote string `json:"carry_answers_note,omitempty"`
}

const FeatureMultiRepo = "multi-repo"

const FeatureBranchStart = "branch-start"

// FeaturePermission marks a server whose run.launch takes permission; an
// older one drops it and runs the agent as root.
const FeaturePermission = "permission"

// FeatureWorkspaceAccess marks a server with workspace-scoped access: it
// reports its administrator as super_admin and serves workspace.access.*. An
// older server reports admin for the same role.
const FeatureWorkspaceAccess = "workspace-access"

// FeatureLogins marks a server that keeps added logins: it serves
// agent.login.*, honours login on run.launch and reports account_login on
// runs. An older server ignores login and launches on the default login.
const FeatureLogins = "logins"

// FeatureLoginsPerUseUnshared marks a server that adds a login billed per
// use with Use for shares off. An older server adds every login shared.
const FeatureLoginsPerUseUnshared = "logins-per-use-unshared"

// FeatureLoginsShareChoice marks a server whose agent.login.add takes
// shared and whose agent.login.list returns share_new. An older server
// ignores shared and adds the login by FeatureLoginsPerUseUnshared's rule.
const FeatureLoginsShareChoice = "logins-share-choice"

// FeatureLoginsUsageCredits marks a server that serves
// agent.login.usage_credits. An older server refuses it as an unknown
// method.
const FeatureLoginsUsageCredits = "logins-usage-credits"

// FeatureLoginsUsageLimit marks a server that serves
// agent.login.usage_limit. An older server refuses it as an unknown method.
const FeatureLoginsUsageLimit = "logins-usage-limit"

// FeatureLaunchWait marks a server whose run.launch takes wait and that
// serves launch.waiting.*. An older server refuses wait as an unknown
// param.
const FeatureLaunchWait = "launch-wait"

// FeatureLaunchLimits marks a server that holds a launch's own limits to
// its session limits unless a super admin launches. An older server gives
// a launch whatever limits it asks for.
const FeatureLaunchLimits = "launch-limits"

// CapabilityRunRepos is listed in a gateway's capability methods but is not an RPC method.
const CapabilityRunRepos = "run.repos"

// FeatureFileOps marks a server that serves files.download, files.rename
// and files.remove, and whose files.upload takes overwrite. An older server
// refuses the three as unknown methods and ignores overwrite.
const FeatureFileOps = "file-ops"

// CapabilityFileOps is FeatureFileOps in a gateway's capability methods; it
// is not an RPC method.
const CapabilityFileOps = "files.ops"

// FeatureFileSearch marks a server that serves files.find and files.search.
// An older server refuses both as unknown methods.
const FeatureFileSearch = "file-search"

// CapabilityFileSearch is FeatureFileSearch in a gateway's capability
// methods.
const CapabilityFileSearch = "files.search"

type WorkspaceListResult struct {
	Workspaces []Workspace `json:"workspaces"`
}

type WorkspaceGetParams struct {
	WorkspaceID string `json:"workspace_id"`
}

type WorkspaceGetResult struct {
	Workspace Workspace `json:"workspace"`
}

type MemberListResult struct {
	Members []Member `json:"members"`
	// MergedInto maps the id of each member a merge absorbed, which
	// history still names, to the member it is now.
	MergedInto map[string]string `json:"merged_into,omitempty"`
}

// AccountListResult: Accounts are those the caller may launch with;
// SharedWith are members allowed to launch with the caller's account.
type AccountListResult struct {
	Accounts   []Member `json:"accounts"`
	SharedWith []Member `json:"shared_with"`
}

// AccountMemberParams addresses the other side of an account share. For
// account.share/revoke the authenticated caller is always the account owner.
type AccountMemberParams struct {
	MemberID string `json:"member_id"`
}

// MemberColorParams: empty MemberID means the caller; anyone else requires
// a super admin. Color is the member's chosen color on both themes;
// Automatic, without Color, hands the choice back to the server.
type MemberColorParams struct {
	MemberID  string `json:"member_id,omitempty"`
	Color     string `json:"color"`
	Automatic bool   `json:"automatic,omitempty"`
}

// FeatureAutomaticColor marks a server that draws each member a color per
// theme and whose member.color takes automatic. An older server refuses
// automatic as an invalid color.
const FeatureAutomaticColor = "automatic-color"

type MemberColorResult struct {
	Member Member `json:"member"`
}

// member.picture and workspace.icon read the GitHub picture of a member
// and of a workspace's owner; member.picture.refresh asks GitHub for a
// member's again.
const (
	MethodMemberPicture        = "member.picture"
	MethodMemberPictureRefresh = "member.picture.refresh"
	MethodWorkspaceIcon        = "workspace.icon"
)

// MemberPictureParams names a member; empty MemberID means the caller.
// member.picture.refresh for anyone else requires a super admin.
type MemberPictureParams struct {
	MemberID string `json:"member_id,omitempty"`
}

type MemberPictureRefreshResult struct {
	Member Member `json:"member"`
}

// PictureResult is a picture as GitHub sent it: its bytes, their type and
// their sha256 in hex, whose first 12 digits are its version.
type PictureResult struct {
	ContentType string `json:"content_type"`
	Bytes       []byte `json:"bytes"`
	SHA256      string `json:"sha256"`
}

// FeatureMemberPictures marks a server that fetches members' and
// workspace owners' GitHub pictures and serves member.picture,
// member.picture.refresh and workspace.icon.
const FeatureMemberPictures = "member-pictures"

// MemberRenameParams: empty MemberID means the caller; anyone else requires
// the admin role.
type MemberRenameParams struct {
	MemberID    string `json:"member_id,omitempty"`
	DisplayName string `json:"display_name"`
}

type MemberRenameResult struct {
	Member Member `json:"member"`
}

// MemberGitParams: an empty field clears that half back to its fallback.
// MemberID defaults to the caller.
type MemberGitParams struct {
	MemberID string `json:"member_id,omitempty"`
	Name     string `json:"name"`
	Email    string `json:"email"`
}

type MemberGitResult struct {
	Member Member `json:"member"`
}

type GitHubConnectResult struct {
	Login       string `json:"login"`
	SigningKey  string `json:"signing_key"`
	Fingerprint string `json:"fingerprint"`
}

// GitHubProbeResult.Status is "ok", "missing" (no gh on PATH), "broken" (gh
// would not run) or "outdated".
type GitHubProbeResult struct {
	Status string `json:"status"`
	// Minimum is the oldest gh the login check can read.
	Version string `json:"version,omitempty"`
	Minimum string `json:"minimum"`
	// Detail is what gh, or the container that could not run it, printed.
	Detail string `json:"detail,omitempty"`
	// SavedImage is the caller's own saved image, if any.
	Image      string `json:"image"`
	SavedImage string `json:"saved_image,omitempty"`
	// Path is set only when gh resolves inside the caller's environment
	// home, so it outlives every image.
	Path string `json:"path,omitempty"`
	// AdminRemedy must run before Remedy; both are omitted while gh is fine.
	Remedy      string `json:"remedy,omitempty"`
	AdminRemedy string `json:"admin_remedy,omitempty"`
}

// RunLaunchParams.Task is optional in tui mode and required in headless
// mode.
type RunLaunchParams struct {
	WorkspaceID string `json:"workspace_id"`
	Task        string `json:"task,omitempty"`
	Harness     string `json:"harness"`
	// Empty is "acp" where the agent's enhanced mode is installed on the
	// account, else "tui".
	Mode string `json:"mode,omitempty"`
	// Model is passed to the agent as is; empty keeps the agent's default.
	Model string `json:"model,omitempty"`
	// Effort is one of the agent's effort_levels; empty keeps the agent's
	// default.
	Effort string `json:"effort,omitempty"`
	// Permission is "root", "default" or "isolated"; empty is "default".
	Permission string `json:"permission,omitempty"`
	// PermissionPrompts is "ask" or "allow" for ACP tool requests.
	// Empty follows the caller's setting or the account default.
	// Client is ClientDashboard from a dashboard and empty otherwise.
	// The server records the kind of client with the choice.
	PermissionPrompts string `json:"permission_prompts,omitempty"`
	Client            string `json:"client,omitempty"`
	// Empty means the caller's own account.
	AccountMemberID string `json:"account_member_id,omitempty"`
	// Login names one of the account's logins, "default" or an added
	// login's id; only the account's owner may name one. Empty starts from
	// the account's first login the launcher may use, in its owner's order.
	Login string `json:"login,omitempty"`
	// CachedBase retries a transient base-capture failure with the accepted
	// mirror commit; one launch consumes it.
	CachedBase string `json:"cached_base,omitempty"`
	// FallbackAccountMemberIDs are the accounts to launch on, in order, when
	// the requested account's usage is exhausted; omitted means every
	// account the caller may launch on, most remaining usage first.
	FallbackAccountMemberIDs []string `json:"fallback_account_member_ids,omitempty"`
	// NoFallback keeps the launch on the requested account.
	NoFallback bool `json:"no_fallback,omitempty"`
	// IdempotencyKey makes a retry by the same member return the run the
	// first launch started instead of starting another.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// Wait keeps a launch the server has no memory or disk for: the result
	// then has no run and says where it waits (RunLaunchResult.Waiting),
	// and the server starts it when there is room. Without it such a
	// launch is refused with -32004.
	Wait bool `json:"wait,omitempty"`
	// ExtraWorkspaceIDs must differ from each other and from WorkspaceID.
	ExtraWorkspaceIDs []string `json:"extra_workspace_ids,omitempty"`
	// Children is the run's own child-run setting: "on", "off", or empty to
	// follow the launcher's.
	Children string `json:"children,omitempty"`
	// Limits override the server's run limits for this run; a zero field
	// follows them.
	Limits *RunLimits `json:"limits,omitempty"`
	// LinearIssueURL links the run to a Linear issue, in the form
	// https://linear.app/<workspace>/issue/<TEAM>-<number>[/<slug>]. Empty
	// takes the first such link in Task.
	LinearIssueURL string `json:"linear_issue_url,omitempty"`
	FromBranch     string `json:"from_branch,omitempty"`
	FromWorkspace  bool   `json:"from_workspace,omitempty"`
	ContinueBranch bool   `json:"continue_branch,omitempty"`
	PullRequest    int    `json:"pull_request,omitempty"`
	// PullRequestRepository binds a picker selection to the reviewed source.
	// A number alone looks up the PR in the current source (session --pr).
	PullRequestRepository string `json:"pull_request_repository,omitempty"`
	// Branch is the name of the session's branch, used exactly as given
	// after trimming the space around it, and final: the agent cannot
	// rename it. The launch is refused with -32602 when the name is not a
	// valid branch name, is longer than 200 bytes, starts with refs/ or
	// HEAD/, is main, master, HEAD, the base or the mirrored base, is or
	// nests with aether-prepared, or is taken by or nests with an existing
	// branch. Empty or blank lets the server name it.
	Branch string `json:"branch,omitempty"`
	// MachineID pins the session to a joined machine, or to this server
	// with RunMachineServer. Empty lets the server pick. A pinned machine
	// that cannot take the session refuses the launch with the reason.
	MachineID string `json:"machine_id,omitempty"`
}

// ErrorReasonInvalidBranchName is the data.reason of the -32602 run.launch
// returns for a refused branch; data.field is "branch".
const ErrorReasonInvalidBranchName = "invalid_branch_name"

// BranchNameRefusal is the Data of that refusal.
type BranchNameRefusal struct {
	Reason string `json:"reason"`
	Field  string `json:"field"`
}

// RunLaunchResult is a RunResult; Replayed is true when IdempotencyKey
// matched an earlier launch, whose run it is.
// SkippedFallbackAccounts are the fallback accounts the launch left out
// because checking them failed; a replay does not repeat them.
type RunLaunchResult struct {
	// Run is absent when Waiting is set.
	Run                     Run              `json:"run,omitzero"`
	Replayed                bool             `json:"replayed,omitempty"`
	SkippedFallbackAccounts []SkippedAccount `json:"skipped_fallback_accounts,omitempty"`
	// Waiting is the launch waiting for room, for a request with Wait. The
	// same request with the same idempotency_key returns it again while it
	// waits, and its session once it started.
	Waiting *LaunchWaiting `json:"waiting,omitempty"`
	// Limits are the launch's own limits as the session was given them.
	// LimitsAsked is set when that is less than the launch asked for: only
	// a super admin's launch may exceed the server's session limits.
	Limits      *RunLimits `json:"limits,omitempty"`
	LimitsAsked *RunLimits `json:"limits_asked,omitempty"`
}

const (
	// MethodLaunchWaitingList lists the caller's launches that wait for
	// room and those that stopped waiting without a session in the last
	// 24 hours.
	MethodLaunchWaitingList = "launch.waiting.list"
	// MethodLaunchWaitingCancel stops one of the caller's waiting launches.
	MethodLaunchWaitingCancel = "launch.waiting.cancel"
)

// LaunchWaiting is a launch the server had no room for. It is not a session
// until its state is "started", when ID is its session's.
type LaunchWaiting struct {
	// ID is the session ID reserved for it.
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	Harness     string `json:"harness"`
	Task        string `json:"task,omitempty"`
	// State is "waiting", "starting" (an attempt is under way), "started",
	// "cancelled", "expired" (no room within 24 hours) or "refused" (a
	// check every launch makes failed at an attempt).
	State string `json:"state"`
	// Refusal is the server's last refusal as a launch would get it, or
	// why a launch that did not start ended.
	Refusal string `json:"refusal"`
	// Attempts counts the tries since the first refusal, and Passed the
	// launches the server admitted while this one waited.
	Attempts int `json:"attempts"`
	Passed   int `json:"passed"`
	// IdempotencyKey is the request's, absent when it had none.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	CreatedAt      string `json:"created_at"`
	// ExpiresAt is when a launch still waiting ends "expired".
	ExpiresAt string `json:"expires_at"`
	EndedAt   string `json:"ended_at,omitempty"`
}

type LaunchWaitingListParams struct {
	// ID returns that one launch, of any state and age.
	ID string `json:"id,omitempty"`
	// WholeTask, with ID, returns that launch's whole task as it was
	// sent, only to the member who launched it.
	WholeTask bool `json:"whole_task,omitempty"`
}

type LaunchWaitingListResult struct {
	Waiting []LaunchWaiting `json:"waiting"`
}

type LaunchWaitingCancelParams struct {
	ID string `json:"id"`
}

// SkippedAccount is a fallback account a launch left out and why; no
// account means listing the candidates failed.
type SkippedAccount struct {
	AccountMemberID string `json:"account_member_id,omitempty"`
	Error           string `json:"error"`
}

// RunListPage is the most finished sessions one page of run.list holds,
// and the most session IDs it takes.
const RunListPage = 100

// RunListTaskBytes is the most task text a run.list row carries.
const RunListTaskBytes = 512

// RunListParams are the params of run.list. With none it answers the
// current sessions the caller reaches, which are the open ones, the
// completed ones that await their owner's review and the finished ones
// whose container the server keeps, and the RunListPage finished sessions
// that changed status last. No answer grows with the sessions a server has
// ever run or the workspaces it holds.
type RunListParams struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	MemberID    string `json:"member_id,omitempty"`
	// ActiveOnly answers the open sessions alone.
	ActiveOnly bool `json:"active_only,omitempty"`
	// Archived answers a page of the archived sessions, which are all
	// finished, and no current ones.
	Archived bool `json:"archived,omitempty"`
	// Query keeps the sessions that hold each of its words in their title,
	// task, branch, ID, agent or workspace name.
	Query string `json:"query,omitempty"`
	// Any answers a search instead of a listing: the RunListPage sessions
	// that hold the most of Query's words, at least one, best first and
	// the newest first among equals, with no History.
	Any bool `json:"any,omitempty"`
	// Before is a RunHistory's NextBefore: the answer is that workspace's
	// next page of finished sessions and no current ones. It needs
	// WorkspaceID.
	Before string `json:"before,omitempty"`
	// IDs answers exactly these sessions, whatever their status, and
	// ignores every other param.
	IDs []string `json:"ids,omitempty"`
	// TopLevel pages the rows of a list that draws subsessions under their
	// parent, in the order it shows them. The finished subsessions are left
	// out of the page and of the History row counts: each is reached
	// through the session it is listed under, whose row counts it. The
	// sessions that ended failed or interrupted come first, the last to
	// change status first among them and among the rest; archived ones come
	// the last archived first.
	TopLevel bool `json:"top_level,omitempty"`
	// Parents answers these sessions and one page, across them, of the
	// finished subsessions below them, those that ended failed or
	// interrupted first and the newest first among each, and ignores every
	// other param but Before: the NextBefore of one parent's row, which
	// continues that parent alone.
	Parents []string `json:"parents,omitempty"`
	// Ancestors adds, whatever else is asked, every session an answered
	// one is listed under, at any depth: a client that draws trees then
	// never holds a subsession without its parent.
	Ancestors bool `json:"ancestors,omitempty"`
}

// RunListResult is the result of run.list: the current sessions oldest
// first, then one page of the finished ones newest first. History is
// present, empty when no session has finished, on every answer that pages;
// a server from before pages answers every session and no History.
type RunListResult struct {
	Runs    []Run        `json:"runs"`
	History []RunHistory `json:"history,omitzero"`
}

// RunHistory is one workspace's finished sessions as a run.list answer
// left them: NextBefore continues that workspace past the page answered,
// empty when nothing older is left, and the counts are of every finished
// session the params keep, on the page or not. Finished are the rows not
// archived and Archived the archived ones. Failed and ArchivedFailed count,
// among the finished sessions not archived and the archived ones, those
// that ended failed or interrupted, subsessions included even when
// TopLevel leaves them out of the rows. Owners splits the counts by the
// member who owns each session: one entry per member who owns any it
// counts, sorted by member ID; a server from before it sends none. The Mine
// counts are the caller's own among each, its entry in Owners, kept for
// clients from before Owners.
type RunHistory struct {
	WorkspaceID        string           `json:"workspace_id"`
	NextBefore         string           `json:"next_before,omitempty"`
	Finished           int              `json:"finished"`
	FinishedMine       int              `json:"finished_mine"`
	Archived           int              `json:"archived"`
	ArchivedMine       int              `json:"archived_mine"`
	Failed             int              `json:"failed"`
	FailedMine         int              `json:"failed_mine"`
	ArchivedFailed     int              `json:"archived_failed"`
	ArchivedFailedMine int              `json:"archived_failed_mine"`
	Owners             []RunOwnerCounts `json:"owners"`
}

// RunOwnerCounts is one member's share of a RunHistory's counts.
type RunOwnerCounts struct {
	MemberID       string `json:"member_id"`
	Finished       int    `json:"finished"`
	Archived       int    `json:"archived"`
	Failed         int    `json:"failed"`
	ArchivedFailed int    `json:"archived_failed"`
}

// RunSubsessions counts the finished subsessions below a session, at any
// depth: the ones a list shows under it, which are attached to it,
// archived exactly when it is, and under a parent the caller reaches.
// Failed are those of Finished that ended failed or interrupted.
// NextBefore is set on a row a Parents read asked for while older
// subsessions than its page are left.
type RunSubsessions struct {
	Finished   int    `json:"finished"`
	Failed     int    `json:"failed"`
	NextBefore string `json:"next_before,omitempty"`
}

// RunIDParams are the params of methods addressing one run by ID
// (run.get, run.kill, run.release, run.delete, run.pause, run.pull).
type RunIDParams struct {
	RunID string `json:"run_id"`
}

type RunPullParams struct {
	RunID string `json:"run_id"`
	Repo  string `json:"repo,omitempty"`
}

// RunResult is the result of methods returning one run
// (run.launch, run.get, run.close, run.relaunch).
type RunResult struct {
	Run Run `json:"run"`
	// PullRequests are the pull requests the run opened, newest first, as
	// Aether last recorded them without asking GitHub; only run.get sets it.
	PullRequests []RecordedPullRequest `json:"pull_requests,omitempty"`
}

// RecordedPullRequest is a run's pull request as Aether last observed it at
// CheckedAt. Repo is the run's repos[].workspace_id that owns it, empty for
// the run's own repository.
type RecordedPullRequest struct {
	Repo       string     `json:"repo,omitempty"`
	Repository string     `json:"repository"`
	Number     int        `json:"number"`
	URL        string     `json:"url"`
	State      string     `json:"state"`
	Title      string     `json:"title,omitempty"`
	HeadBranch string     `json:"head_branch,omitempty"`
	BaseBranch string     `json:"base_branch,omitempty"`
	Draft      bool       `json:"draft,omitempty"`
	MergedAt   *time.Time `json:"merged_at,omitempty"`
	CheckedAt  time.Time  `json:"checked_at"`
}

// RunInjectParams.IdempotencyKey makes a retry return the original room
// mutation.
type RunInjectParams struct {
	RunID          string   `json:"run_id"`
	Message        string   `json:"message"`
	Attachments    []string `json:"attachments,omitempty"`
	IdempotencyKey string   `json:"idempotency_key"`
	// Steer adds the message to an enhanced run's running turn instead of
	// queueing it.
	Steer bool `json:"steer,omitempty"`
	// Holding the control lease skips the moderation delay.
	ControlSessionID  string `json:"control_session_id,omitempty"`
	ControlGeneration uint64 `json:"control_generation,omitempty"`
}

// RunCloseParams.Outcome is "merged" or "abandoned".
type RunCloseParams struct {
	RunID   string `json:"run_id"`
	Outcome string `json:"outcome"`
}

type RunHandoffParams struct {
	RunID      string `json:"run_id"`
	ToMemberID string `json:"to_member_id"`
}

// RunProtectParams: run.protect is owner or admin only.
type RunProtectParams struct {
	RunID     string `json:"run_id"`
	Protected bool   `json:"protected"`
}

type RunArchiveParams struct {
	RunID    string `json:"run_id"`
	Archived bool   `json:"archived"`
}

// Run review actions.
const (
	RunReviewComplete = "complete"
	RunReviewLater    = "later"
	RunReviewNotYet   = "not-yet"
)

// RunReviewParams.Action is RunReviewComplete, RunReviewLater or
// RunReviewNotYet.
type RunReviewParams struct {
	RunID  string `json:"run_id"`
	Action string `json:"action"`
}

// Run conversation actions.
const (
	RunConversationRetry = "retry"
	RunConversationNew   = "new"
)

// RunConversationParams.Action is RunConversationRetry, which restores the
// conversation the session records, or RunConversationNew, which starts
// another in its place.
type RunConversationParams struct {
	RunID  string `json:"run_id"`
	Action string `json:"action"`
}

// RunConversationRestored is RunConversationResult.Opened when the
// conversation the session recorded is open again.
const RunConversationRestored = "restored"

// RunConversationResult.Opened is RunConversationRestored or
// RunConversationNew: a retry starts a new conversation too when the
// session records none to restore. A server from before the field sends
// none.
type RunConversationResult struct {
	Opened string `json:"opened"`
}

// RunSeenParams: run.seen is open to any member who may view the run.
type RunSeenParams struct {
	RunID string `json:"run_id"`
}

// WorkspaceSettingsParams: admin only. SteerOthers is "" (permissive) or
// "admins_only"; nil leaves the key out. Questions, when set, turns the
// workspace's questions on or off; a request that sets it and has no
// steer_others key changes only questions. Knowledge works the same way
// for the knowledge switch, which no help text or dashboard control names
// until Release 1 of the knowledge layer is on (docs/knowledge.md).
// BranchPrefix, when set, is the prefix of the branch names the
// workspace's new sessions get, "" for none; it works the same way, and a
// prefix the server refuses, or null, changes nothing. A request with none of the
// four keys sets steer_others to "".
type WorkspaceSettingsParams struct {
	WorkspaceID  string  `json:"workspace_id"`
	SteerOthers  *string `json:"steer_others,omitempty"`
	Questions    *bool   `json:"questions,omitempty"`
	Knowledge    *bool   `json:"knowledge,omitempty"`
	BranchPrefix *string `json:"branch_prefix,omitempty"`
}

type WorkspaceSettingsResult struct {
	Workspace Workspace `json:"workspace"`
}

// WorkspaceOriginParams: an empty Origin clears it.
type WorkspaceOriginParams struct {
	WorkspaceID string `json:"workspace_id"`
	Origin      string `json:"origin"`
}

type WorkspaceOriginResult struct {
	Workspace Workspace `json:"workspace"`
}

// RunPullResult holds fetch coordinates; the transfer is a normal git fetch
// over the exec git transport.
type RunPullResult struct {
	Repo        string `json:"repo,omitempty"`
	WorkspaceID string `json:"workspace_id"`
	RepoPath    string `json:"repo_path"`
	Branch      string `json:"branch"`
}

// SubscribeRequest is the single line a client sends after opening the
// events subsystem.
type SubscribeRequest struct {
	WorkspaceID string   `json:"workspace_id,omitempty"`
	RunID       string   `json:"run_id,omitempty"`
	Types       []string `json:"types,omitempty"`
	Replay      bool     `json:"replay,omitempty"`
	AfterSeq    uint64   `json:"after_seq,omitempty"`
}

// On failure the server sends OK false with a code and closes the channel.
// Data is the failing Error's data; the local gateway sets it.
type SubscribeResponse struct {
	OK    bool            `json:"ok"`
	Code  int             `json:"code,omitempty"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// TerminalEpoch identifies one logical terminal incarnation. An empty epoch
// is the legacy/unknown value and must never authorize a delta resume.
type TerminalEpoch string

// TerminalSequence counts client-visible terminal bytes in publication order.
type TerminalSequence uint64

// TerminalPosition's Epoch and Sequence must always be copied and compared
// together.
type TerminalPosition struct {
	Epoch    TerminalEpoch    `json:"resume_id,omitempty"`
	Sequence TerminalSequence `json:"cursor,omitempty"`
}

// Valid: sequence zero is a valid position; an empty epoch is not.
func (p TerminalPosition) Valid() bool { return p.Epoch != "" }

func terminalPosition(position TerminalPosition, resumeID string, cursor uint64) TerminalPosition {
	if position != (TerminalPosition{}) {
		return position
	}
	return TerminalPosition{Epoch: TerminalEpoch(resumeID), Sequence: TerminalSequence(cursor)}
}

func legacyTerminalPosition(position TerminalPosition, resumeID string, cursor uint64) (string, uint64) {
	position = terminalPosition(position, resumeID, cursor)
	return string(position.Epoch), uint64(position.Sequence)
}

// AttachRequest geometry precedence is pty-req > header > 80x24; a Follow
// client's geometry is ignored.
type AttachRequest struct {
	RunID    string `json:"run_id"`
	ReadOnly bool   `json:"read_only,omitempty"`
	// Screen asks for compact current state instead of full history.
	Screen bool `json:"screen,omitempty"`
	// Interactive enables NDJSON input/control frames on a framed attach.
	Interactive bool `json:"interactive,omitempty"`
	Cols        uint `json:"cols,omitempty"`
	Rows        uint `json:"rows,omitempty"`
	Framed      bool `json:"framed,omitempty"`
	// Shell requires write.
	Shell       string `json:"shell,omitempty"`
	Incarnation string `json:"incarnation,omitempty"`
	// Follow imposes no size: the PTY is the minimum over non-followers.
	// Framed output reports size changes before bytes drawn at that size.
	Follow bool `json:"follow,omitempty"`
	// Resume skips scrollback replay so taking control is a state change,
	// not a redraw.
	Resume bool `json:"resume,omitempty"`
	// Legacy; new code uses Position so epoch and sequence come from one
	// observation.
	Cursor   uint64 `json:"cursor,omitempty"`
	ResumeID string `json:"resume_id,omitempty"`
	// Position is encoded with the legacy flat resume_id and cursor keys.
	Position TerminalPosition `json:"-"`
	// One logical client tab, stable across reconnects.
	ControlSessionID string `json:"control_session_id,omitempty"`
	// ControlGeneration is the fenced generation the client expects.
	ControlGeneration uint64 `json:"control_generation,omitempty"`
	// Takeover explicitly displaces another controller.
	Takeover       bool `json:"takeover,omitempty"`
	ReleaseControl bool `json:"release_control,omitempty"`
}

func (r AttachRequest) ResumePosition() TerminalPosition {
	return terminalPosition(r.Position, r.ResumeID, r.Cursor)
}

// SetResumePosition updates the typed value and its legacy compatibility fields.
func (r *AttachRequest) SetResumePosition(position TerminalPosition) {
	r.Position = position
	r.ResumeID, r.Cursor = legacyTerminalPosition(position, "", 0)
}

// MarshalJSON preserves the legacy flat resume_id/cursor wire shape.
func (r AttachRequest) MarshalJSON() ([]byte, error) {
	type wire AttachRequest
	out := wire(r)
	out.ResumeID, out.Cursor = legacyTerminalPosition(r.Position, r.ResumeID, r.Cursor)
	return json.Marshal(out)
}

// UnmarshalJSON accepts old payloads with missing or zero position fields.
func (r *AttachRequest) UnmarshalJSON(data []byte) error {
	type wire AttachRequest
	var decoded wire
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*r = AttachRequest(decoded)
	r.Position = TerminalPosition{Epoch: TerminalEpoch(r.ResumeID), Sequence: TerminalSequence(r.Cursor)}
	return nil
}

// AttachResponse carries the session's live geometry, or the requested one
// when no session exists yet. On failure OK is false and the server closes.
type AttachResponse struct {
	OK                   bool   `json:"ok"`
	Cols                 uint   `json:"cols,omitempty"`
	Rows                 uint   `json:"rows,omitempty"`
	Framed               bool   `json:"framed,omitempty"`
	TerminalID           string `json:"terminal_id,omitempty"`
	Incarnation          string `json:"incarnation,omitempty"`
	ServerOwnedResponder bool   `json:"server_owned_responder,omitempty"`
	// Bytes of scrollback replay that follow the ack before live output.
	Replay int `json:"replay,omitempty"`
	// Earlier recorded output expired; replay bytes remain exact retained output.
	TruncatedBefore bool `json:"truncated_before,omitempty"`
	// Legacy; Position is authoritative.
	Cursor   uint64 `json:"cursor,omitempty"`
	ResumeID string `json:"resume_id,omitempty"`
	// Position is encoded with the legacy flat resume_id and cursor keys.
	Position TerminalPosition `json:"-"`
	// Resumed false means the replay is the whole scrollback, not a delta.
	Resumed bool `json:"resumed,omitempty"`
	// ControllerID is the member currently holding writable control.
	ControllerID      string `json:"controller_id,omitempty"`
	ControlGeneration uint64 `json:"control_generation,omitempty"`
	// RFC3339.
	ControlExpiresAt string          `json:"control_expires_at,omitempty"`
	HasControl       bool            `json:"has_control,omitempty"`
	Code             int             `json:"code,omitempty"`
	Error            string          `json:"error,omitempty"`
	Data             json.RawMessage `json:"data,omitempty"`
}

func (r AttachResponse) HighWater() TerminalPosition {
	return terminalPosition(r.Position, r.ResumeID, r.Cursor)
}

// SetHighWater updates the typed value and its legacy compatibility fields.
func (r *AttachResponse) SetHighWater(position TerminalPosition) {
	r.Position = position
	r.ResumeID, r.Cursor = legacyTerminalPosition(position, "", 0)
}

// MarshalJSON quotes cursors above JavaScript's exact integer range.
func (r AttachResponse) MarshalJSON() ([]byte, error) {
	type wire AttachResponse
	out := wire(r)
	out.ResumeID, out.Cursor = legacyTerminalPosition(r.Position, r.ResumeID, r.Cursor)
	return json.Marshal(struct {
		wire
		Cursor any `json:"cursor,omitempty"`
	}{wire: out, Cursor: marshalTerminalCursor(out.Cursor)})
}

func (r *AttachResponse) UnmarshalJSON(data []byte) error {
	type wire AttachResponse
	var decoded struct {
		wire
		Cursor json.RawMessage `json:"cursor"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	cursor, err := unmarshalTerminalCursor(decoded.Cursor)
	if err != nil {
		return err
	}
	decoded.wire.Cursor = cursor
	*r = AttachResponse(decoded.wire)
	r.Position = TerminalPosition{Epoch: TerminalEpoch(r.ResumeID), Sequence: TerminalSequence(r.Cursor)}
	return nil
}

// Attach exit statuses for a live attach dropped by a failed authorization
// re-check. 0 and 1 are a normal end and a post-ack failure.
const (
	// A read-only attach of the same run is still allowed.
	AttachExitSteerRevoked = 3
	// Every attach of the member ends, read-only ones included.
	AttachExitMembershipRevoked = 4
	// Another tab took control or the lease lapsed; not a permission
	// withdrawal, so the client may reconnect read-only.
	AttachExitControlRevoked = 5
)

// RemoteExitError is a nonzero subsystem exit status, from SSH or the
// in-process transport.
type RemoteExitError struct{ Status int }

func (e *RemoteExitError) Error() string {
	return fmt.Sprintf("remote exited with status %d", e.Status)
}

// SyncRequest.Force overrides the refusal while the run is `running`.
type SyncRequest struct {
	RunID string `json:"run_id"`
	Force bool   `json:"force,omitempty"`
}

// After an OK SyncResponse the stream is a mutagen remote endpoint session
// rooted at the run's worktree.
type SyncResponse struct {
	OK    bool            `json:"ok"`
	Code  int             `json:"code,omitempty"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// SyncConflictParams: the target resolver reads run_id, so the Steer gate
// applies to the run the overlay was opened against.
type SyncConflictParams struct {
	RunID         string   `json:"run_id"`
	SyncSessionID string   `json:"sync_session_id,omitempty"`
	Files         []string `json:"files"`
}

// AgentDefinition paths are absolute container paths; validation lives in
// internal/harness.Definition.Validate.
type AgentDefinition struct {
	Name            string   `json:"name"`
	Executable      string   `json:"executable"`
	TUIArgs         []string `json:"tui_args"`
	HeadlessArgs    []string `json:"headless_args"`
	ACPArgs         []string `json:"acp_args,omitempty"`
	ACPMode         string   `json:"acp_mode,omitempty"`
	ProfileRoot     string   `json:"profile_root,omitempty"`
	CredentialPaths []string `json:"credential_paths,omitempty"`
	DenyNames       []string `json:"deny_names,omitempty"`
}

type AgentRegisterParams struct {
	Definition AgentDefinition `json:"definition"`
}

type AgentRegisterResult struct {
	Definition AgentDefinition `json:"definition"`
}

type AgentListResult struct {
	Agents []AgentInfo `json:"agents"`
}

// AgentListParams: empty means the caller's own account.
type AgentListParams struct {
	AccountMemberID string `json:"account_member_id,omitempty"`
}

// AgentInfo.Source is "shipped" or "member".
type AgentInfo struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	// Glyph is the shipped agent's name, or "custom" for a member's own.
	Glyph     string `json:"glyph"`
	Source    string `json:"source"`
	Installed bool   `json:"installed"`
	// Enhanced is "native", "adapter" or "none".
	Enhanced               string `json:"enhanced"`
	EnhancedInstalled      bool   `json:"enhanced_installed"`
	Switchable             bool   `json:"switchable"`
	Unwindable             bool   `json:"unwindable,omitempty"`
	SideQuestions          bool   `json:"side_questions,omitempty"`
	StandardSideQuestions  bool   `json:"standard_side_questions,omitempty"`
	AssistantSideQuestions bool   `json:"assistant_side_questions,omitempty"`
	// Executable is the command the agent runs, which a member's agent may
	// name differently from the agent.
	Executable string `json:"executable"`
	// LoginFound checks the launch home for login paths, and on the
	// member's own account for a login the agent keeps elsewhere in the
	// home, not for a working session. Nil when the agent declares no login
	// path.
	LoginFound *bool `json:"login_found,omitempty"`
	// LoginProblem is why the login cannot sign the agent in: what its file
	// holds, or the agent's own refusal of a turn. Empty when the server
	// knows of none. LoginBlocksLaunch: a launch on the account is refused
	// over it unless a workspace variable signs the agent in.
	LoginProblem      string `json:"login_problem,omitempty"`
	LoginBlocksLaunch bool   `json:"login_blocks_launch,omitempty"`
	// "acp" when enhanced mode is installed, else "tui": the mode a launch
	// that names none starts in.
	DefaultMode string `json:"default_mode"`
	// EnhancedDefault: setup recommends Enhanced and starts on it, installed
	// yet or not. False for an agent a server definition overrides, whose
	// command may serve no ACP.
	EnhancedDefault bool `json:"enhanced_default"`
	// EffortLevels are the effort or thinking levels a launch may pass;
	// empty when the agent has no effort setting.
	EffortLevels []string `json:"effort_levels,omitempty"`
	// WakeStandardRefusal is why a run that waits for mail from its child
	// runs cannot use the agent in Standard mode; empty when it can.
	WakeStandardRefusal string `json:"wake_standard_refusal,omitempty"`
	// Empty for member-owned custom agents.
	InstallScript string `json:"install_script,omitempty"`
	// InstallScript followed by the pinned adapter's install.
	EnhancedInstallScript string `json:"enhanced_install_script,omitempty"`
	// LoginCommand is the vendor's sign-in command; empty for member-owned
	// custom agents. LoginKind is "device" when it prints a URL and code and
	// needs nothing typed back, else "interactive".
	LoginCommand string `json:"login_command,omitempty"`
	LoginKind    string `json:"login_kind,omitempty"`
	// ConsoleLoginCommand signs in with an Anthropic Console account instead
	// of a subscription; empty when the agent offers no such choice.
	ConsoleLoginCommand string `json:"console_login_command,omitempty"`
	APIKeyLogin         bool   `json:"api_key_login,omitempty"`
	// SignInSandbox: the caller's default login signs in in a sandbox of
	// its own, which agent.login.add starts with replace "default", not in
	// their terminal. SignInRefused is why this server signs it in nowhere.
	SignInSandbox bool   `json:"sign_in_sandbox,omitempty"`
	SignInRefused string `json:"sign_in_refused,omitempty"`
	// SavedLoginKind describes the caller's saved Codex login in person.
	SavedLoginKind string `json:"saved_login_kind,omitempty"`
	// Why a launch on a shared account would be refused; at most one is set,
	// and none for the caller's own account.
	LoginMissing   bool   `json:"login_missing,omitempty"`
	OwnAccountOnly bool   `json:"own_account_only,omitempty"`
	Unavailable    string `json:"unavailable,omitempty"`
}

type AgentInstallParams struct {
	Name     string `json:"name"`
	Enhanced bool   `json:"enhanced,omitempty"`
}

// AgentInstallResult's install flags are read from the home even when Error
// is set.
type AgentInstallResult struct {
	LogTail           string `json:"log_tail"`
	Installed         bool   `json:"installed"`
	EnhancedInstalled bool   `json:"enhanced_installed"`
	Error             string `json:"error,omitempty"`
}

type AgentRemoveParams struct {
	Name string `json:"name"`
}

// AgentRemoveResult lists the ~/.local/bin links a shipped agent's removal
// deleted. A member agent's removal deletes a definition and lists nothing.
type AgentRemoveResult struct {
	Removed []string `json:"removed,omitempty"`
}

// AgentModelsParams: AccountMemberID as in AgentListParams; Refresh bypasses
// the server's cache.
type AgentModelsParams struct {
	Name            string `json:"name"`
	AccountMemberID string `json:"account_member_id,omitempty"`
	Refresh         bool   `json:"refresh,omitempty"`
}

// AgentModel.ID is the value a launch passes as the model.
type AgentModel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

const (
	ModelSourceAgent = "agent"
	ModelSourceCache = "cache"
	ModelSourceNone  = "none"
)

// AgentModelsResult.Error is the last failed discovery's error, also when
// Models holds the last list that worked.
type AgentModelsResult struct {
	Models       []AgentModel `json:"models"`
	DefaultLabel string       `json:"default_label,omitempty"`
	Source       string       `json:"source"`
	FetchedAt    string       `json:"fetched_at,omitempty"`
	Error        string       `json:"error,omitempty"`
}
