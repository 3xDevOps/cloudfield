package scheduler

import (
	"context"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/evidence"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// UseBaseCapture attaches the base-capture service, built after the scheduler.
func (s *Scheduler) UseBaseCapture(c BaseCapture) {
	s.mu.Lock()
	s.cfg.Bases = c
	s.mu.Unlock()
}

// UseEvidence attaches the evidence service, built after the scheduler.
func (s *Scheduler) UseEvidence(e EvidenceService) {
	s.mu.Lock()
	s.evidence = e
	s.mu.Unlock()
}

type EvidenceService interface {
	Capture(context.Context, evidence.Request) (protocol.EvidencePacket, error)
	CaptureBeforeCleanup(context.Context, evidence.Request, func(context.Context) error) (protocol.EvidencePacket, error)
}

// EvidencePurger serializes explicit run deletion with evidence capture. The
// cleanup callback is invoked under the evidence service's per-run lock only
// after every packet artifact and manifest has been purged.
type EvidencePurger interface {
	PurgeRun(context.Context, domain.WorkspaceID, domain.RunID, func(context.Context) error) error
}

// TeamMemory builds the team memory brief a run launched in workspace by
// member carries, leaving run out of it; empty when there is nothing to say.
// KnowledgePack is the context pack session p.RunID gets, as reader may
// see it, where the workspace's knowledge switch selects the pack, at the
// version version gives its hash.
type TeamMemory interface {
	LaunchBrief(ctx context.Context, workspace domain.WorkspaceID, member domain.MemberID, run domain.RunID) (string, error)
	KnowledgePack(ctx context.Context, reader domain.MemberID, p protocol.KnowledgeContextParams, quoted bool, version func(hash string) int) (pack, route protocol.KnowledgeContextResult, err error)
}

type GitEngine interface {
	CreateRunCheckoutAt(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseCommit, baseBranch, prefix, task, origin string, copyObjects bool) (checkoutPath, branch string, err error)
	// ReopenRunCheckout gives a session made before its checkouts again:
	// each one still there as it is, or else a new one at its branch tip.
	// DropReopenedCheckout removes the ones it made new.
	ReopenRunCheckout(ctx context.Context, run *domain.Run, origins map[domain.WorkspaceID]string, copyObjects, carried bool, resetAfter string) (gitengine.Reopened, error)
	DropReopenedCheckout(ctx context.Context, reopened gitengine.Reopened) error
	// ReoriginRunCheckout gives run's checkouts still on disk the origins a
	// reopen would.
	ReoriginRunCheckout(ctx context.Context, run *domain.Run, origins map[domain.WorkspaceID]string, carried bool, resetAfter string) error
	// TakeCheckoutReset returns, once, what the last reset of key's
	// checkout after a confined sandbox did.
	TakeCheckoutReset(key domain.RunID) (guest.Reset, error)
	// KeptCheckoutOf reports a checkout a reopen would keep.
	KeptCheckoutOf(key domain.RunID) (gitengine.KeptRunCheckout, error)
	// CreateSpareCheckoutAt is CreateRunCheckoutAt for a spare session,
	// which has no branch in the workspace's repository until a launch
	// claims it.
	CreateSpareCheckoutAt(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseCommit, baseBranch, prefix, origin string, copyObjects bool) (checkoutPath, branch string, err error)
	// SwitchSpareBase makes spare session run, whose checkout in its VM
	// nothing has written to, the session a launch from commit on
	// baseBranch would have made, and returns the steps it took.
	SwitchSpareBase(ctx context.Context, run domain.RunID, commit, baseBranch string) ([]guest.Step, error)
	// CreateNamedRunCheckoutAt is CreateRunCheckoutAt on exactly the
	// branch a person named at launch (gitengine.Engine.CreateNamedRunCheckoutAt).
	CreateNamedRunCheckoutAt(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseCommit, baseBranch, branch, origin string, copyObjects bool) (checkoutPath, made string, err error)
	CreateContinuingCheckout(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseCommit, baseBranch, prefix, working, origin string, copyObjects bool) (checkoutPath, backup string, err error)
	// CheckLaunchBranch returns the branch name a launch on baseBranch in
	// ws gives its session, or why it refuses it
	// (gitengine.Engine.CheckLaunchBranch).
	CheckLaunchBranch(ctx context.Context, ws domain.WorkspaceID, baseBranch, name string) (string, error)
	// NameRunBranch makes spare session run the branch a launch of task
	// under prefix reserves, or named when a person gave it, and returns its name. The
	// branch in the checkout is the caller's to rename.
	NameRunBranch(ctx context.Context, run domain.RunID, prefix, task, named string) (branch string, err error)
	// RenameRunBranch moves session run's branch to prefix+name, or that
	// name with the session's id when it is taken or, for an automatic
	// name, reserved, and has inCheckout
	// rename it in the session's checkout (gitengine.Engine.RenameRunBranch).
	RenameRunBranch(ctx context.Context, run domain.RunID, prefix, name string, automatic bool, inCheckout func(old, renamed string) error) (branch string, err error)
	// RunBranch is session run's branch in the repository, after ending a
	// rename a server stopped in (gitengine.Engine.RunBranch).
	RunBranch(ctx context.Context, run domain.RunID) (string, error)
	// ReleaseSpareBranch deletes what spare session run holds in the
	// repository of ws, the branch of a claim that did not finish included.
	ReleaseSpareBranch(ctx context.Context, ws domain.WorkspaceID, run domain.RunID) error
	// CollectCopies has run's working copies commit their files and its
	// checkout take their commits (gitengine.Engine.CollectCopies).
	CollectCopies(ctx context.Context, run domain.RunID, message string, author domain.GitIdentity) error
	CommitAll(ctx context.Context, run domain.RunID, message string, author domain.GitIdentity, signingKey []byte) (commit string, err error)
	PublishRunBranch(ctx context.Context, run domain.RunID) (commit string, err error)
	// PublishHelperBranch publishes head, which the checkout of session
	// host holds, as the branch of run, a subsession beside host
	// (gitengine.Engine.PublishHelperBranch).
	PublishHelperBranch(ctx context.Context, run, host domain.RunID, head string) (commit string, err error)
	// PublishKept publishes a kept checkout's commits as checkout cleanup
	// does, never over a branch a member moved elsewhere or deleted.
	PublishKept(ctx context.Context, run domain.RunID) error
	// RetryRefusedPublish publishes again what an ended session's refused
	// publish kept (gitengine.Engine.RetryRefusedPublish).
	RetryRefusedPublish(ctx context.Context, r domain.PublishRefusal, owner domain.WorkspaceID) error
	// PublishRefusalNote is what an ended session's page says about r.
	PublishRefusalNote(r domain.PublishRefusal) string
	// PublishRefusalCommand raises r's workspace bound enough for r.
	PublishRefusalCommand(r domain.PublishRefusal) string
	// RemoveRunCheckout removes the checkouts of run that hold nothing their
	// branches lack (gitengine.Engine.RemoveRunCheckout); CheckUncarried
	// records first what each holds that a commit cannot carry, and
	// DiscardRunCheckout removes them whatever they hold.
	RemoveRunCheckout(ctx context.Context, run domain.RunID) error
	CheckUncarried(ctx context.Context, run domain.RunID) error
	DiscardRunCheckout(ctx context.Context, run domain.RunID) error
	// ProveSaved answers with the HEAD of each of run's checkouts once
	// branches hold all of their work, and saves nothing; PinSaved keeps
	// those commits, and CheckSaved reports whether run can be opened
	// again with them (gitengine.Engine.ProveSaved).
	ProveSaved(ctx context.Context, run, parent *domain.Run) ([]domain.SavedCheckout, error)
	PinSaved(ctx context.Context, saved []domain.SavedCheckout) error
	// SyncIgnored writes the ignored files of saved to the server's disk
	// (gitengine.Engine.SyncIgnored).
	SyncIgnored(ctx context.Context, saved []domain.SavedCheckout) error
	// KeepIgnored has cleanup keep the checkouts of saved that hold
	// ignored files, and ForgetReturn takes back that
	// and PinSaved (gitengine.Engine.KeepIgnored).
	KeepIgnored(saved []domain.SavedCheckout) error
	ForgetReturn(saved []domain.SavedCheckout) error
	// SetIgnoredAside moves those files out of a setup script's reach, and
	// ReturnIgnored puts them back (gitengine.Engine.SetIgnoredAside).
	SetIgnoredAside(ctx context.Context, key domain.RunID) error
	ReturnIgnored(ctx context.Context, key domain.RunID) (moved []string, err error)
	CheckSaved(ctx context.Context, run *domain.Run, saved []domain.SavedCheckout) (onBranch bool, err error)
	RemoveRunHistory(ctx context.Context, run domain.RunID) error
	StartDiffWatch(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID) error
	// ForgetFinalTrees stops taking run's last commit for what its VM
	// checkouts hold, for a session that runs on after it.
	ForgetFinalTrees(run domain.RunID) error
	StopDiffWatch(run domain.RunID)
	LastFileChange(run domain.RunID) (time.Time, bool)
	// SnapshotNow publishes the changes run's watch has seen, so an event
	// published after it falls after them (gitengine.Engine.SnapshotNow).
	SnapshotNow(ctx context.Context, run domain.RunID)
	// IsVMCheckout reports a checkout on a disk of the session's VM, whose
	// files the VM's own user already owns.
	IsVMCheckout(run domain.RunID) bool
	// HostCheckout reports a checkout that is a directory on the server and
	// outlives the session's sandbox; false when that cannot be told.
	HostCheckout(run domain.RunID) bool
	// CheckoutBytes is what a checkout takes of the server's disk; ok is
	// false when that cannot be told (gitengine.Engine.CheckoutBytes).
	CheckoutBytes(ctx context.Context, key domain.RunID) (n int64, ok bool)
}

type PTYHost interface {
	StartSession(ctx context.Context, key ptyhost.SessionKey, att runtime.Attachment) error
	StartFreshSession(ctx context.Context, key ptyhost.SessionKey, att runtime.Attachment) error
	SessionGeneration(key ptyhost.SessionKey) uint64
	StopSession(ctx context.Context, key ptyhost.SessionKey) error
	RemoveRunTranscripts(ctx context.Context, run domain.RunID) error
	RemoveSessionTranscript(ctx context.Context, key ptyhost.SessionKey) error
	LeftSignInTranscripts(member domain.MemberID) ([]domain.LoginID, error)
	ItemLogPath(run domain.RunID) string
	StopSessionsWithPrefix(ctx context.Context, prefix string)
	ActiveSessions(prefix string) []ptyhost.SessionKey
	LastOutput(key ptyhost.SessionKey) (time.Time, bool)
	LastInput(key ptyhost.SessionKey) (time.Time, bool)
	Drafting(key ptyhost.SessionKey) time.Time
	Submitted(key ptyhost.SessionKey) time.Time
	SealInput(keys []ptyhost.SessionKey, fn func() error) (ran bool, err error)
	LastLine(ctx context.Context, run domain.RunID, wait time.Duration) (string, error)
	Inject(ctx context.Context, key ptyhost.SessionKey, actorName, actorColor, message, submit string) error
	InjectPasted(ctx context.Context, key ptyhost.SessionKey, actorName, actorColor, message, submit string) error
	Annotate(ctx context.Context, key ptyhost.SessionKey, actorName, actorColor, message string) error
}
