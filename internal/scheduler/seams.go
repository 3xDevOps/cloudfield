package scheduler

import (
	"context"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/evidence"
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
type TeamMemory interface {
	Brief(ctx context.Context, workspace domain.WorkspaceID, member, reader domain.MemberID, run domain.RunID) (string, error)
}

type GitEngine interface {
	CreateRunCheckoutAt(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseCommit, baseBranch, task, origin string) (checkoutPath, branch string, err error)
	// CreateSpareCheckoutAt is CreateRunCheckoutAt for a spare session,
	// which has no branch in the workspace's repository until a launch
	// claims it.
	CreateSpareCheckoutAt(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseCommit, baseBranch, origin string) (checkoutPath, branch string, err error)
	// AdvanceSpareBase brings the checkout of spare session run, in its
	// VM, the commits from its base up to commit, a descendant of it on
	// its base branch.
	AdvanceSpareBase(ctx context.Context, run domain.RunID, commit string) error
	// NameRunBranch makes spare session run the branch a launch of task
	// reserves and returns its name. The branch in the checkout is the
	// caller's to rename.
	NameRunBranch(ctx context.Context, run domain.RunID, task string) (branch string, err error)
	// ReleaseSpareBranch deletes what spare session run holds in the
	// repository of ws, the branch of a claim that did not finish included.
	ReleaseSpareBranch(ctx context.Context, ws domain.WorkspaceID, run domain.RunID) error
	CommitAll(ctx context.Context, run domain.RunID, message string, author domain.GitIdentity, signingKey []byte) (commit string, err error)
	PublishRunBranch(ctx context.Context, run domain.RunID) (commit string, err error)
	RemoveRunCheckout(ctx context.Context, run domain.RunID) error
	RemoveRunHistory(ctx context.Context, run domain.RunID) error
	StartDiffWatch(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID) error
	StopDiffWatch(run domain.RunID)
	LastFileChange(run domain.RunID) (time.Time, bool)
	// IsVMCheckout reports a checkout on a disk of the session's VM, whose
	// files the VM's own user already owns.
	IsVMCheckout(run domain.RunID) bool
	// HostCheckout reports a checkout that is a directory on the server and
	// outlives the session's sandbox; false when that cannot be told.
	HostCheckout(run domain.RunID) bool
	// SealCheckout is for a session frozen in a VM about to be saved: it
	// reports whether run's checkouts hold nothing uncommitted, and then
	// records that, with the branch published, until UnsealCheckout, which
	// comes before the session runs again. CheckoutSealed reads the record:
	// CommitAll and PublishRunBranch then need nothing from the VM.
	// CheckoutSettled reports, once StopDiffWatch returned and without
	// asking the VM, whether the last snapshot of each of run's checkouts
	// in a VM is its published commit, so SealCheckout is worth trying.
	CheckoutSettled(ctx context.Context, run domain.RunID) bool
	SealCheckout(ctx context.Context, run domain.RunID) (bool, error)
	CheckoutSealed(run domain.RunID) bool
	UnsealCheckout(run domain.RunID) error
}

type PTYHost interface {
	StartSession(ctx context.Context, key ptyhost.SessionKey, att runtime.Attachment) error
	SessionGeneration(key ptyhost.SessionKey) uint64
	StopSession(ctx context.Context, key ptyhost.SessionKey) error
	RemoveRunTranscripts(ctx context.Context, run domain.RunID) error
	RemoveSessionTranscript(ctx context.Context, key ptyhost.SessionKey) error
	ItemLogPath(run domain.RunID) string
	StopSessionsWithPrefix(ctx context.Context, prefix string)
	ActiveSessions(prefix string) []ptyhost.SessionKey
	LastOutput(key ptyhost.SessionKey) (time.Time, bool)
	LastInput(key ptyhost.SessionKey) (time.Time, bool)
	Drafting(key ptyhost.SessionKey) time.Time
	LastLine(ctx context.Context, run domain.RunID, wait time.Duration) (string, error)
	Inject(ctx context.Context, key ptyhost.SessionKey, actorName, actorColor, message, submit string) error
	InjectPasted(ctx context.Context, key ptyhost.SessionKey, actorName, actorColor, message, submit string) error
	Annotate(ctx context.Context, key ptyhost.SessionKey, actorName, actorColor, message string) error
}
