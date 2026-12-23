package sshd

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/hostproc"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
)

// GitTransport is the SSH server's view of the git engine (*gitengine.Engine).
type GitTransport interface {
	UploadPack(ctx context.Context, ws domain.WorkspaceID, stdin io.Reader, stdout, stderr io.Writer) (exitCode int, err error)
	ReceivePack(ctx context.Context, ws domain.WorkspaceID, stdin io.Reader, stdout, stderr io.Writer) (exitCode int, err error)
	// CheckBranchPrefix is why ws's sessions cannot take prefix for their
	// branch names, wrapping gitengine.ErrBranchPrefix, or nil.
	CheckBranchPrefix(ctx context.Context, ws domain.WorkspaceID, prefix string) error
}

// VMSync serves the live overlay of a checkout that lives in its session's
// VM. A GitTransport that has no such checkouts does not implement it.
type VMSync interface {
	VMSyncRoot(run domain.RunID) (string, bool)
	ServeVMSync(ctx context.Context, run domain.RunID, stream io.ReadWriteCloser) error
}

// PTYAttacher is the SSH server's view of the PTY host (*ptyhost.Host).
type PTYAttacher interface {
	Attach(ctx context.Context, key ptyhost.SessionKey, client ptyhost.AttachClient, conn io.ReadWriter, resize <-chan [2]uint) error
	// Replay opens a finite retained transcript window with atomic metadata;
	// os.ErrNotExist when the run never recorded one.
	Replay(run domain.RunID) (ptyhost.ReplayWindow, error)
	// RecentReplay returns a bounded suffix of a run's recorded transcript.
	RecentReplay(run domain.RunID, maxBytes int) (ptyhost.ReplayWindow, error)
	// Snapshot returns the compact current screen for a finished-run attach.
	Snapshot(run domain.RunID) (ptyhost.ScreenSnapshot, error)
}

// PTYHistoryReader is separate from PTYAttacher so attach-only adapters stay
// small. Implementations return at most limit lines, oldest first.
type PTYHistoryReader interface {
	History(ctx context.Context, run domain.RunID, before, query string, limit int) (ptyhost.HistoryPage, error)
}

// RunLauncherWithOptions is implemented by schedulers that can pin a launch to
// a caller-supplied base observation.
type RunLauncherWithOptions interface {
	LaunchWithOptions(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode, opts domain.LaunchOptions) (*domain.Run, error)
}

var errLaunchOptionsUnsupported = errors.New("sshd: launch options (a cached base, a model or an effort) are not supported")

func launchWithOptions(ctx context.Context, runs RunController, workspace domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode, opts domain.LaunchOptions) (*domain.Run, error) {
	if launcher, ok := runs.(RunLauncherWithOptions); ok {
		return launcher.LaunchWithOptions(ctx, workspace, member, account, task, harness, mode, opts)
	}
	if harness == "codex" && opts.AccountLogin.Added() || opts.Intent || opts.Base != nil || opts.CachedBase != "" || opts.Model != "" || opts.Effort != "" || len(opts.ExtraWorkspaces) > 0 || opts.Limits != (domain.RunLimits{}) || opts.LinearIssueURL != "" || opts.Branch != "" || (opts.Permission != "" && opts.Permission != domain.PermissionDefault) {
		return nil, errLaunchOptionsUnsupported
	}
	return runs.Launch(ctx, workspace, member, account, task, harness, mode)
}

// RunController is the SSH server's view of the scheduler (*scheduler.Scheduler).
type RunController interface {
	// TryHoldOwnership holds run's ownership while a handoff transfers it,
	// and returns the release; it reports false at once while a launch
	// gives the session's agent its first context.
	TryHoldOwnership(run domain.RunID) (func(), bool)
	// MoveHelperOut takes run, where it is a subsession beside its
	// session, out of that session's VM before a handoff, and does nothing
	// for any other run. The caller holds no lock of the handoff.
	MoveHelperOut(ctx context.Context, run domain.RunID) error
	// RevokeHandedOffPack takes the owner's context pack out of run's
	// files, under the hold, before a handoff transfers it.
	RevokeHandedOffPack(ctx context.Context, run domain.RunID) error
	// ClearWithdrawnPacks takes the context packs the workspace's sessions
	// may no longer read out of their files, once its switch is off.
	ClearWithdrawnPacks(ctx context.Context, workspace domain.WorkspaceID)
	// Machine measures the machine as admission and the guards do, and VMs
	// counts its session VMs.
	Machine(ctx context.Context) scheduler.MachineStatus
	VMs() domain.VMCounts
	// AwakeSessions lists the sessions that hold an awake session, and
	// StartOrder the order free ones go to the starts that wait.
	// ApplyAwakeSettings puts changed awake settings into force.
	AwakeSessions() []domain.AwakeSession
	StartOrder(ctx context.Context, queue string, asks []domain.StartAsk) ([]domain.RunID, error)
	// StartWaits gives a start queue has just taken its place in that
	// order, before the queue's next StartOrder.
	StartWaits(ctx context.Context, queue string, ask domain.StartAsk) error
	// StartLeft drops the place of a start queue no longer tries.
	StartLeft(queue string, run domain.RunID)
	ApplyAwakeSettings(ctx context.Context) error
	HomeLockHolders(ctx context.Context, member domain.MemberID, target *os.File) ([]scheduler.HomeLock, []hostproc.Lock, error)
	// CaptureLaunchBase captures a workspace's base now, for a launch that
	// starts from it once the server has room.
	CaptureLaunchBase(ctx context.Context, workspace domain.WorkspaceID, cached string) (domain.LaunchBase, error)
	Launch(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode) (*domain.Run, error)
	// ValidateLaunch resolves member's launch of harness on account with
	// model and effort as Launch does, without starting it.
	ValidateLaunch(ctx context.Context, member, account domain.MemberID, harness string, mode domain.LaunchMode, model, effort string) error
	// CheckSharedLaunch reports whether member's launch of harness on
	// account would be refused over the harness or the account owner's
	// login, and why, resolving it as Launch does.
	CheckSharedLaunch(ctx context.Context, member, account domain.MemberID, harness string) (scheduler.SharedLaunch, string, error)
	// FallbackLaunchable reports whether member's launch of harness in mode
	// on account can stand in for one on requested as a usage fallback,
	// which never borrows the owner's installation.
	// StartLogin is the login a launch by member on account starts from
	// when it names none.
	StartLogin(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, harness string, mode domain.LaunchMode, permission domain.Permission) (domain.LoginID, error)
	// LoginPayer is what signs the agent in, in a session in home's home,
	// whatever added login it mounts: a workspace variable or home's agent
	// settings. A launch then chooses between no logins. Empty when nothing
	// does.
	LoginPayer(ctx context.Context, workspace domain.WorkspaceID, home domain.MemberID, harness string, mode domain.LaunchMode) (string, error)
	// LoginUsageUnknown reports whether a launch in home's home that names
	// no login counts the usage of login, its start, as unknown: billed per
	// use, or a default login whose kind cannot be read.
	LoginUsageUnknown(ctx context.Context, home domain.MemberID, login domain.Account, harness string) (bool, error)
	FallbackLaunchable(ctx context.Context, member, requested domain.MemberID, account domain.Account, harness string, mode domain.LaunchMode, permission domain.Permission) (bool, error)
	// LoginProblem is why agent's login in account's home cannot sign it
	// in for a launch by member, empty when the server knows of none, and
	// whether a launch is refused over it.
	LoginProblem(member, account domain.MemberID, agent string, profile harness.Profile) (problem string, blocks bool, err error)
	// DefaultMode is the mode member's launch of harness on account starts
	// in when it names none: Enhanced where the agent's ACP server is
	// installed, else Standard.
	DefaultMode(ctx context.Context, member, account domain.MemberID, harness string) (domain.LaunchMode, error)
	// AgentModels lists the models harness offers on account, resolving the
	// harness and the account owner's login as Launch does.
	AgentModels(ctx context.Context, member, account domain.MemberID, harness string, refresh bool) (protocol.AgentModelsResult, error)
	// CachedAgentModels is AgentModels' fresh cached answer for harness on
	// account, without probing; false when there is none.
	CachedAgentModels(account domain.MemberID, harness string) (protocol.AgentModelsResult, bool)
	ContainerAddr(ctx context.Context, run domain.RunID) (string, error)
	TerminalContainerAddr(ctx context.Context, member domain.MemberID) (string, error)
	Kill(ctx context.Context, run domain.RunID, actor domain.MemberID) error
	// FinalizeBranch makes run's branch name final as it stands, before a
	// member fetches it.
	FinalizeBranch(ctx context.Context, run domain.RunID) error
	// RevokeAccount starts moving grantee's live runs on owner's account,
	// whose share was just removed, to another account, or stopping them.
	RevokeAccount(owner, grantee domain.MemberID)
	Release(ctx context.Context, run domain.RunID, actor domain.MemberID) error
	// ReleaseSandbox is Release of sandbox, the instance run.get reported,
	// refused once the session has another.
	ReleaseSandbox(ctx context.Context, run domain.RunID, actor domain.MemberID, sandbox string) error
	DeleteRun(ctx context.Context, run domain.RunID, actor domain.MemberID) error
	Pause(ctx context.Context, run domain.RunID, actor domain.MemberID) error
	Resume(ctx context.Context, run domain.RunID, actor domain.MemberID) error
	// Paused reports whether the run's container is currently frozen;
	// unknown or finished runs report false.
	Paused(run domain.RunID) bool
	// Sleep is the live run's idle sleep; a run that is awake has none but
	// why its conversation is not open.
	Sleep(run domain.RunID) scheduler.SleepState
	// OpenConversation opens the conversation of a live run that has none
	// open: it restores the one the run records, or, anew, starts another
	// in its place, as it also does when the run records none. It reports
	// whether the recorded one was restored, or why no conversation opened.
	OpenConversation(ctx context.Context, run domain.RunID, actor domain.MemberID, anew bool) (restored bool, err error)
	// WakeRun starts a sleeping run's container and restores its agent,
	// returning once it can take input or with the wake's error.
	WakeRun(ctx context.Context, run domain.RunID, actor domain.MemberID) error
	// SettleSleep waits for a sleep of the run that is under way to finish.
	SettleSleep(ctx context.Context, run domain.RunID) error
	// HoldRunAwake wakes a sleeping run and keeps it awake until release,
	// which counts as the run's last activity.
	HoldRunAwake(ctx context.Context, run domain.RunID) (release func(), err error)
	// HoldRunConnection is HoldRunAwake for a connection into run's
	// sandbox: it holds off the sandbox's sleep but not its release, and
	// starts no sandbox for a session that has none.
	HoldRunConnection(ctx context.Context, run domain.RunID) (release func(), err error)
	// NoteUse records that a person used run just now, which holds off the
	// release of its sandbox.
	NoteUse(run domain.RunID)
	// NoteWork records that bytes crossed a port forwarded into run's
	// sandbox, which holds off its timed release.
	NoteWork(run domain.RunID)
	// NoteTyping records a member typing in the run's composer.
	NoteTyping(run domain.RunID)
	// Cause is what chose activity for the live run; empty when unknown or
	// when the run's activity has since changed.
	Cause(run domain.RunID, activity domain.RunActivity) events.RunStatusCause
	// InputOpened is when each of the run's pending requests opened.
	InputOpened(run domain.RunID) map[domain.RunInputRequest]time.Time
	// Stalled names the fact that makes the live run stalled while it shows
	// activity; empty when it is not.
	Stalled(run domain.RunID, activity domain.RunActivity) domain.Stall
	// UsageLimited reports whether the live run's agent last reported
	// that its turn stopped on the account's usage limit.
	UsageLimited(run domain.RunID) bool
	// Warning is the Enhanced session's warning the run shows beside
	// its reason while it shows activity; empty when it shows none.
	Warning(run domain.RunID, activity domain.RunActivity) string
	// Wait is the evidence behind the reported wait the live, unpaused run
	// shows with activity; nil when it shows none.
	Wait(run domain.RunID, activity domain.RunActivity) *domain.RunWait
	// Liveness is the live or provisioning Enhanced run's turn phase, last
	// agent progress and connection state; ok is false for any other run.
	Liveness(run domain.RunID) (domain.RunLiveness, bool)
	// CurrentTurn is when the turn the live run's agent is in started; ok
	// is false while it is in none.
	CurrentTurn(run domain.RunID) (time.Time, bool)
	// Owned lists the runs the scheduler holds runtime state for, finished
	// ones whose end has not removed their sandbox yet included.
	Owned() ([]domain.RunID, error)
	// PendingInputs returns an independent snapshot of unresolved requests;
	// unknown or terminated run lifetimes return an empty list.
	PendingInputs(run domain.RunID) []domain.RunInputRequest
	// InputState is PendingInputs read with whether the run's needs are
	// held back, under one lock.
	InputState(run domain.RunID) ([]domain.RunInputRequest, bool)
	Inject(ctx context.Context, run domain.RunID, actor domain.MemberID, prompt domain.AgentPrompt, steer bool, delivered func(error)) (string, error)
	// AskSideQuestion answers beside the session without adding to the agent's conversation.
	AskSideQuestion(ctx context.Context, run domain.RunID, request scheduler.SideQuestionRequest) (string, error)
	ReadImage(ctx context.Context, runID domain.RunID, reference string) ([]byte, string, error)
	ACPSubscribe(run domain.RunID, afterSeq int64) (scheduler.ACPStream, error)
	DefaultAutoAllowActive(run *domain.Run) bool
	// ACPPending lists an enhanced run's open requests with their options;
	// nil without a live session.
	ACPPending(run domain.RunID) []acphost.Request
	// ACPPendingReplayed is ACPPending once a session a restart reattached
	// has its unanswered requests pending again.
	ACPPendingReplayed(ctx context.Context, run domain.RunID) ([]acphost.Request, error)
	// ACPAnswer resolves a pending request of an enhanced run's agent; the
	// first answer wins. values is the form answer for an accepted question.
	ACPAnswer(run domain.RunID, requestID, optionID string, values map[string]any) error
	// DecideSudo answers a Default run's sudo request for member; the first
	// decision wins, and a later one is scheduler.ErrSudoNotPending.
	DecideSudo(ctx context.Context, run domain.RunID, request string, allow bool, member domain.MemberID) error
	ACPCancel(ctx context.Context, run domain.RunID) error
	// Interrupt asks run's agent to stop the turn it is in, or returns
	// scheduler.ErrNoInterrupt for an agent that takes none from outside
	// its terminal. stopped waits for the agent's answer.
	Interrupt(ctx context.Context, run *domain.Run, actor domain.MemberID) (stopped func() error, err error)
	ACPSetOption(ctx context.Context, run domain.RunID, optionID string, value any) error
	// ACPSetModelEffort sets an enhanced run's model, then its effort, by
	// value, and returns the two as the agent then reports them; an empty
	// one is left as it is. What it set is recorded on the timeline with
	// actor. scheduler.ErrNoSuchOption refuses one the run's agent has no
	// option for.
	ACPSetModelEffort(ctx context.Context, run *domain.Run, actor domain.MemberID, model, effort string) (nowModel, nowEffort string, err error)
	// ACPHistory reads up to limit items before beforeSeq, oldest first;
	// zero reads from the newest.
	ACPHistory(run domain.RunID, beforeSeq int64, limit int) (acphost.HistoryPage, error)
	ACPItem(run domain.RunID, seq int64) (acphost.Item, error)
	ReadACPImage(run domain.RunID, id string) ([]byte, string, error)
	TerminalProgram(ctx context.Context, run domain.RunID) bool
	AgentSwitchable(ctx context.Context, member, account domain.MemberID, harness string) (bool, error)
	AgentOverridden(name string) bool
	// WakeRefusal is why a run of agent that waits for mail cannot run in
	// mode: Aether could not wake it when mail arrives.
	WakeRefusal(agent string, mode domain.LaunchMode) error
	SwitchMode(ctx context.Context, run domain.RunID, actor domain.MemberID, mode domain.LaunchMode, admit func(begin func() error) error) error
	SwitchHarness(ctx context.Context, run domain.RunID, actor domain.MemberID, target string, carry bool, admit func(begin func() error) error) error
	Unwind(ctx context.Context, run domain.RunID, actor domain.MemberID, seq int64, undo, files bool, admit func(begin func() error) error) error
	SubscriptionChoices(ctx context.Context, run domain.RunID, owner domain.MemberID) ([]scheduler.Subscription, error)
	SwitchSubscription(ctx context.Context, run domain.RunID, owner domain.MemberID, target domain.Account, admit func(func() error) error) error
	Switching(run domain.RunID) domain.LaunchMode
	CloseRun(ctx context.Context, run domain.RunID, actor domain.MemberID, outcome domain.RunStatus) error
	// ResumeSession reopens an ended run with the build of a new sandbox
	// started, and answers with the open row.
	ResumeSession(ctx context.Context, run domain.RunID, actor domain.MemberID, opts scheduler.ResumeOptions) (*domain.Run, error)
	// Sandbox is the run's sandbox; a run the scheduler holds no record of
	// reports none, with no released time.
	Sandbox(run domain.RunID) scheduler.SandboxState
	SetArchived(ctx context.Context, run domain.RunID, actor domain.MemberID, archived bool) (*domain.Run, error)
	// Seen clears the run's finish_unopened flag, and its outcome_unseen
	// flag when actor owns the run. Clearing a clear flag returns the run
	// unchanged.
	Seen(ctx context.Context, run domain.RunID, actor domain.MemberID) (*domain.Run, error)
	// Review records actor's complete or later on the run's outcome
	// (protocol.RunReview*).
	Review(ctx context.Context, run domain.RunID, actor domain.MemberID, action string, reportedOnly bool) (*domain.Run, error)
	// ReviewFinished completes a run still in Finished: review, a live
	// one only while its review is one of awaiting, and refuses any other
	// or one confirmed refuses, asked with whether the run is paused under
	// the lock the close is decided under. A run it returns still live is
	// still ending.
	ReviewFinished(ctx context.Context, run domain.RunID, actor domain.MemberID, awaiting []domain.RunReview, confirmed func(paused bool) error) (*domain.Run, error)
	// RecordHandoffOperation credits the outgoing owner of a run as a
	// steerer and refreshes the co-author list its container reads, once
	// per handoff operation however often it is retried. Called after the
	// run row already names the new owner.
	RecordHandoffOperation(ctx context.Context, run domain.RunID, from domain.MemberID, operationID string, at time.Time) error
	// PublishRefusals says which branches of a session with no sandbox, or
	// one ending, Cloudfield has not published.
	PublishRefusals(ctx context.Context, run *domain.Run) []protocol.PublishRefusal
	// ReadPublishRefusals is PublishRefusals with the error of a failed
	// read.
	ReadPublishRefusals(ctx context.Context, run *domain.Run) ([]protocol.PublishRefusal, error)
	// RetryPublish publishes the unpublished branches of run, which has no
	// sandbox on this server, again now and answers those still
	// unpublished.
	RetryPublish(ctx context.Context, run *domain.Run) ([]protocol.PublishRefusal, error)
	// RetryPublishAsShown is RetryPublish of the branches a card showed,
	// refused when they read otherwise under the try's hold, or when the try
	// would commit.
	RetryPublishAsShown(ctx context.Context, run *domain.Run, shown []protocol.RepublishBranch) ([]protocol.PublishRefusal, error)
	// DiscardKept deletes the checkouts Cloudfield keeps for run's
	// unpublished branches, and the work only they hold, while run has no
	// sandbox.
	DiscardKept(ctx context.Context, run domain.RunID, actor domain.MemberID) error
	// RefreshMemberCoAuthors rewrites the co-author list of every live run
	// that credits member, after their git identity changed.
	RefreshMemberCoAuthors(ctx context.Context, member domain.MemberID)
	EnsureTerminal(ctx context.Context, member domain.MemberID) (*domain.Terminal, error)
	EnsureTerminalTab(ctx context.Context, member domain.MemberID, tab string, cols, rows uint) error
	// StartAssistantLogin runs agent's sign-in for the member's assistant
	// and returns the PTY session that streams it.
	StartAssistantLogin(ctx context.Context, member domain.MemberID, agent string, cols, rows uint) (ptyhost.SessionKey, error)
	// EndAssistantLogin removes the transcript of a sign-in that exited.
	EndAssistantLogin(ctx context.Context, member domain.MemberID, agent string) error
	StopTerminal(ctx context.Context, member domain.MemberID) error
	// WithStoppedTerminal excludes terminal recreation through afterStop.
	// The callback may lock member caches but must not reenter terminal lifecycle.
	WithStoppedTerminal(ctx context.Context, member domain.MemberID, afterStop func() error) error
	// ForgetOMPAccount stops the omp auth broker of a member who was removed
	// or merged into another.
	ForgetOMPAccount(ctx context.Context, member domain.MemberID)
	TerminalStatus(ctx context.Context, member domain.MemberID) (domain.TerminalStatus, error)
	ExecTerminal(ctx context.Context, member domain.MemberID, command string) (int, string, string, error)
	// DropSpares removes the spare sessions kept ready for member's next
	// launches and for their teammates' on member's account, which no
	// member can see or stop; with wait it returns once their sandboxes
	// are gone.
	DropSpares(ctx context.Context, member domain.MemberID, wait bool)
	// SpareAhead counts member as about to launch in workspace, so the
	// spare sessions of their launches there are made or kept.
	SpareAhead(member domain.MemberID, workspace domain.WorkspaceID)
	SaveEnvironment(ctx context.Context, member domain.MemberID) (string, error)
	ResetEnvironment(ctx context.Context, member domain.MemberID) error
	// DraftEnvironment returns a recipe drafted from what member's
	// environment terminal holds, starting it if needed.
	DraftEnvironment(ctx context.Context, member domain.MemberID) (string, error)
	// DraftRunningEnvironment drafts a recipe as of at from member's
	// running environment terminal, and starts nothing.
	DraftRunningEnvironment(ctx context.Context, member domain.MemberID, at time.Time) (string, error)
	// StopTerminalOf and ResetEnvironmentOf stop or reset member's
	// environment only while it is still the generation its status named.
	StopTerminalOf(ctx context.Context, member domain.MemberID, generation string) error
	ResetEnvironmentOf(ctx context.Context, member domain.MemberID, generation string) error
	// InstallAgent returns the end of the install command's output and its
	// exit code.
	InstallAgent(ctx context.Context, member domain.MemberID, command string) (string, int, error)
	RemoveAgent(ctx context.Context, member domain.MemberID, executables []string) ([]string, error)
	// DefineAgent runs store, which saves member's definition of the agent
	// name that keeps its login at credentialPaths, once nothing of
	// member's still running was made without those paths.
	DefineAgent(ctx context.Context, member domain.MemberID, name string, credentialPaths []string, store func() error) error
	// SaveTerminalImage writes validated image bytes to the target account's
	// persistent home and returns its absolute container-visible path.
	SaveTerminalImage(ctx context.Context, actor domain.MemberID, run domain.RunID, extension string, data []byte) (string, error)
	// SaveTerminalFile is SaveTerminalImage for any file, kept under its
	// sanitised original name.
	SaveTerminalFile(ctx context.Context, actor domain.MemberID, run domain.RunID, name string, data []byte) (string, error)
	// ConnectGitHub finishes the GitHub login the member started with gh
	// auth login in their environment terminal.
	ConnectGitHub(ctx context.Context, member domain.MemberID) (domain.GitHubConnection, error)
	// ProbeGitHubCLI reports the gh in the member's environment terminal
	// before the member is asked to log in with it.
	ProbeGitHubCLI(ctx context.Context, member domain.MemberID) (domain.GitHubCLI, error)
	// HoldShell counts one live interactive terminal attach for the
	// self-update idle check; the returned func releases it.
	HoldShell() func()
	// QueuedBehindTurn lists the room messages queued behind the running
	// turn of run's Enhanced session.
	QueuedBehindTurn(run domain.RunID) []acphost.Behind
}
