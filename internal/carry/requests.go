package carry

import (
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A carry request is a "permission" input request with RequestSessionID,
// an ID starting with RequestPrefix, and the options domain.SudoAllow and
// domain.SudoDeny.
const (
	RequestSessionID = "cloudfield-carry"
	RequestPrefix    = "carry-"
	RefusalPrefix    = "crf-"
)

// RequestKind is what a carried session asks its person to decide.
type RequestKind string

const (
	RequestForcePush   RequestKind = "force_push"
	RequestMerge       RequestKind = "merge"
	RequestGitHubLogin RequestKind = "github_login"
)

// RequestState is where a request stands.
type RequestState string

const (
	RequestWaiting   RequestState = "waiting"
	RequestAllowed   RequestState = "allowed"
	RequestDenied    RequestState = "denied"
	RequestWithdrawn RequestState = "withdrawn"
	RequestDone      RequestState = "done"
	RequestFailed    RequestState = "failed"
)

// Request is one row of carry_requests.
type Request struct {
	ID            string
	RunID         domain.RunID
	WorkspaceID   domain.WorkspaceID
	Kind          RequestKind
	Ref           string
	Old           string
	New           string
	PRNumber      int
	State         RequestState
	CreatedAt     time.Time
	DecidedAt     time.Time
	DecidedBy     domain.MemberID
	DecidedDevice domain.DeviceID
	Result        string
}

// RefusalKind is the rule a carried session's action was refused by.
type RefusalKind string

const (
	RefuseRef              RefusalKind = "ref"
	RefuseTag              RefusalKind = "tag"
	RefuseDelete           RefusalKind = "delete"
	RefusePushOption       RefusalKind = "push_option"
	RefuseRewrite          RefusalKind = "rewrite"
	RefuseWorkflow         RefusalKind = "workflow"
	RefuseDefaultBranch    RefusalKind = "default_branch"
	RefuseForeignBranch    RefusalKind = "foreign_branch"
	RefuseForgeRefused     RefusalKind = "forge_refused"
	RefuseForgeUnreachable RefusalKind = "forge_unreachable"
	RefuseNoLogin          RefusalKind = "no_login"
	RefuseMail             RefusalKind = "mail"
	RefuseMethod           RefusalKind = "method"
)

// Refusal is one row of carry_refusals.
type Refusal struct {
	ID          string
	RunID       domain.RunID
	TreeRoot    domain.RunID
	WorkspaceID domain.WorkspaceID
	Kind        RefusalKind
	Ref         string
	Old         string
	New         string
	Message     string
	At          time.Time
}
