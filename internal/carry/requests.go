package carry

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// A carry request is a "permission" input request with RequestSessionID,
// an ID starting with RequestPrefix, and the options domain.SudoAllow and
// domain.SudoDeny.
const (
	RequestSessionID = "cloudfield-carry"
	RequestPrefix    = "carry-"
	RefusalPrefix    = "crf-"
)

// rewriteWindow is how long an allowed force push may be pushed.
const rewriteWindow = time.Hour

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

// Caller is who acts on a lift or a request. Person is false for a
// connector and for the Assistant.
type Caller struct {
	Member domain.MemberID
	Device domain.DeviceID
	Person bool
}

// Sessions is how the service reaches sessions and their people.
type Sessions interface {
	// Run reads a session.
	Run(ctx context.Context, run domain.RunID) (*domain.Run, error)
	// Name is how a member is named to others.
	Name(ctx context.Context, member domain.MemberID) (string, error)
	// ShowRequest makes request id a Needs you item of run, pushed at once.
	ShowRequest(ctx context.Context, run domain.RunID, id, title string) error
	// HideRequest closes the item ShowRequest made.
	HideRequest(ctx context.Context, run domain.RunID, id string) error
	// Message sends text to the session from Cloudfield; key makes a retry
	// send nothing more.
	Message(ctx context.Context, run domain.RunID, text, key string) error
	// Note writes a timeline note on run by member.
	Note(ctx context.Context, run domain.RunID, by domain.MemberID, text string) error
}

// Merger merges a session's pull request with its home member's login and
// returns the forge's result line.
type Merger interface {
	MergePR(ctx context.Context, run domain.RunID, pr int) (string, error)
}

// SetSessions sets how the service reaches sessions.
func (s *Service) SetSessions(sessions Sessions) { s.sessions = sessions }

// SetMerger sets what merges a pull request.
func (s *Service) SetMerger(m Merger) { s.merger = m }

// RefusedError is a refusal whose Message the caller shows as is. Kind is
// the sentinel it wraps.
type RefusedError struct {
	Message string
	Kind    error
}

func (e *RefusedError) Error() string { return e.Message }
func (e *RefusedError) Unwrap() error { return e.Kind }

var (
	ErrNotPerson     = errors.New("carry: not a person")
	ErrNotOwner      = errors.New("carry: not the owner")
	ErrNotConfined   = errors.New("carry: not confined")
	ErrAlreadyLifted = errors.New("carry: already lifted")
	ErrNotLifted     = errors.New("carry: not lifted")
	ErrClosed        = errors.New("carry: session closed")
	ErrNotWaiting    = errors.New("carry: request does not wait")
	ErrConnectFirst  = errors.New("carry: connect GitHub first")
)

func refused(kind error, format string, args ...any) error {
	return &RefusedError{Message: fmt.Sprintf(format, args...), Kind: kind}
}

// RequestTitle is the Needs you title of a request of session (its title
// or id). rewritten is the number of commits a force push rewrites; base
// the branch a pull request merges into.
func RequestTitle(r Request, session string, rewritten int, base string) string {
	switch r.Kind {
	case RequestForcePush:
		return fmt.Sprintf("Force-push %s to GitHub (%d commits rewritten)", branchOf(r.Ref), rewritten)
	case RequestMerge:
		return fmt.Sprintf("Merge #%d into %s", r.PRNumber, base)
	}
	return fmt.Sprintf("Connect GitHub so %s can push %s", session, branchOf(r.Ref))
}

func branchOf(ref string) string { return strings.TrimPrefix(ref, "refs/heads/") }

func sessionName(run *domain.Run) string { return cmp.Or(run.Title, string(run.ID)) }

func homeOf(run *domain.Run) domain.MemberID { return cmp.Or(run.HomeMemberID, run.MemberID) }

// Raise records r as waiting and shows it to the run's person with title.
// A waiting request of the same run, kind and ref is returned instead of a
// second one.
func (s *Service) Raise(ctx context.Context, r Request, title string) (Request, error) {
	if r.Kind != RequestMerge {
		row, err := s.store.WaitingCarryRequest(ctx, r.RunID, string(r.Kind), r.Ref)
		if err == nil {
			return requestOf(row), nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return Request{}, fmt.Errorf("carry: raise %s: %w", r.Kind, err)
		}
	}
	row := rowOf(r)
	row.CreatedAt = s.now()
	if err := s.store.CreateCarryRequest(ctx, &row); err != nil {
		return Request{}, fmt.Errorf("carry: raise %s: %w", r.Kind, err)
	}
	if err := s.sessions.ShowRequest(ctx, r.RunID, row.ID, title); err != nil {
		return requestOf(&row), fmt.Errorf("carry: show request %s: %w", row.ID, err)
	}
	return requestOf(&row), nil
}

// Decide answers request id for by. Only the run's home member, whose
// GitHub login the request uses, may allow; anyone the caller lets steer
// the session may deny. A request of a closed session is withdrawn.
func (s *Service) Decide(ctx context.Context, id string, allow bool, by Caller) (Request, error) {
	const method = "run.input.respond"
	if !by.Person {
		return Request{}, refused(ErrNotPerson, "%s: a person answers this in Cloudfield, not a connector or the Assistant", method)
	}
	row, err := s.store.GetCarryRequest(ctx, id)
	if err != nil {
		return Request{}, fmt.Errorf("carry: read request %s: %w", id, err)
	}
	run, err := s.sessions.Run(ctx, row.RunID)
	if err != nil {
		return Request{}, fmt.Errorf("carry: read session %s: %w", row.RunID, err)
	}
	if run.Status.Terminal() {
		if err := s.withdrawClosed(ctx, run.ID); err != nil {
			return Request{}, err
		}
		return Request{}, refused(ErrClosed, "session %s is closed, so its request was withdrawn", run.ID)
	}
	home := homeOf(run)
	if allow && by.Member != home {
		name, err := s.sessions.Name(ctx, home)
		if err != nil {
			return Request{}, fmt.Errorf("carry: read member %s: %w", home, err)
		}
		return Request{}, refused(ErrNotOwner, "%s: permission denied: allowing this needs %s, whose GitHub login it uses", method, name)
	}
	if allow && RequestKind(row.Kind) == RequestGitHubLogin {
		return Request{}, refused(ErrConnectFirst, "%s: connect GitHub in Cloudfield; this request closes when the session's next push goes through", method)
	}
	state := RequestDenied
	if allow {
		state = RequestAllowed
	}
	if err := s.store.DecideCarryRequest(ctx, id, string(state), by.Member, string(by.Device), s.now()); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return Request{}, refused(ErrNotWaiting, "%s: request %s no longer waits", method, id)
		}
		return Request{}, fmt.Errorf("carry: decide request %s: %w", id, err)
	}
	if err := s.sessions.HideRequest(ctx, run.ID, id); err != nil {
		return Request{}, fmt.Errorf("carry: close request %s: %w", id, err)
	}
	row.State, row.DecidedBy, row.DecidedDevice = string(state), by.Member, string(by.Device)
	return s.decided(ctx, run, requestOf(row), by.Member)
}

// decided tells the session and the timeline what by decided on r, and
// merges an allowed merge.
func (s *Service) decided(ctx context.Context, run *domain.Run, r Request, by domain.MemberID) (Request, error) {
	name, err := s.sessions.Name(ctx, by)
	if err != nil {
		return r, fmt.Errorf("carry: read member %s: %w", by, err)
	}
	branch := branchOf(r.Ref)
	var message, note string
	switch {
	case r.Kind == RequestForcePush && r.State == RequestAllowed:
		message = fmt.Sprintf("%s allowed the force push of %s; push again with git push --force-with-lease origin HEAD:%s within the hour.", name, branch, branch)
		note = fmt.Sprintf("%s allowed the force push of %s (%s..%s).", name, branch, r.Old, r.New)
	case r.Kind == RequestForcePush:
		message = fmt.Sprintf("%s kept the history of %s; add commits on top instead.", name, branch)
		note = message
	case r.Kind == RequestMerge && r.State == RequestAllowed:
		r, message = s.mergeAllowed(ctx, r)
		note = fmt.Sprintf("%s merged #%d for this session.", name, r.PRNumber)
		if r.State == RequestFailed {
			note = fmt.Sprintf("%s allowed merging #%d; the merge failed: %s", name, r.PRNumber, r.Result)
		}
	case r.Kind == RequestMerge:
		message = fmt.Sprintf("%s did not merge #%d; leave it for them to merge.", name, r.PRNumber)
		note = message
	default:
		message = fmt.Sprintf("%s did not connect GitHub now; your push waits until they do.", name)
		note = message
	}
	return r, errors.Join(
		s.sessions.Message(ctx, run.ID, message, r.ID+":"+string(r.State)),
		s.sessions.Note(ctx, run.ID, by, note))
}

func (s *Service) mergeAllowed(ctx context.Context, r Request) (Request, string) {
	if s.merger == nil {
		r.State, r.Result = RequestFailed, "this server cannot merge for a carried session"
	} else if result, err := s.merger.MergePR(ctx, r.RunID, r.PRNumber); err != nil {
		r.State, r.Result = RequestFailed, err.Error()
	} else {
		r.State, r.Result = RequestDone, result
	}
	if err := s.store.FinishCarryRequest(ctx, r.ID, string(RequestAllowed), string(r.State), r.Result); err != nil {
		r.Result += "; " + err.Error()
	}
	if r.State == RequestFailed {
		return r, fmt.Sprintf("Merging #%d failed: %s", r.PRNumber, r.Result)
	}
	return r, fmt.Sprintf("#%d merged: %s", r.PRNumber, r.Result)
}

// Merge merges pr for run at once while run's tree is lifted, and raises
// a merge request otherwise. base names the branch it merges into.
func (s *Service) Merge(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, pr int, base string) (merged string, requested Request, err error) {
	lifted, err := s.lifted(ctx, run)
	if err != nil {
		return "", Request{}, fmt.Errorf("carry: merge #%d: %w", pr, err)
	}
	if lifted {
		if s.merger == nil {
			return "", Request{}, errors.New("carry: this server cannot merge for a carried session")
		}
		result, err := s.merger.MergePR(ctx, run, pr)
		if err != nil {
			return "", Request{}, fmt.Errorf("carry: merge #%d: %w", pr, err)
		}
		return result, Request{}, nil
	}
	r, err := s.sessions.Run(ctx, run)
	if err != nil {
		return "", Request{}, fmt.Errorf("carry: read session %s: %w", run, err)
	}
	req := Request{RunID: run, WorkspaceID: ws, Kind: RequestMerge, PRNumber: pr}
	req, err = s.Raise(ctx, req, RequestTitle(req, sessionName(r), 0, base))
	return "", req, err
}

// ConsumeRewrite reports whether a force push of ref from old to new was
// allowed within the hour, and uses that allowance up.
func (s *Service) ConsumeRewrite(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, ref, old, new string) (bool, error) {
	id, err := s.store.ConsumeCarryRewrite(ctx, run, ws, ref, old, new, s.now().Add(-rewriteWindow))
	if err != nil {
		return false, fmt.Errorf("carry: read allowed force pushes: %w", err)
	}
	return id != "", nil
}

// Accepted withdraws the force-push requests of ref that a push the
// endpoint accepted made stale.
func (s *Service) Accepted(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, ref string) error {
	stale, err := s.store.StaleCarryForcePushes(ctx, run, ws, ref, s.now())
	if err != nil {
		return fmt.Errorf("carry: withdraw stale force pushes: %w", err)
	}
	var errs []error
	for _, r := range stale {
		errs = append(errs,
			s.sessions.HideRequest(ctx, run, r.ID),
			s.sessions.Message(ctx, run, fmt.Sprintf("The force push of %s is no longer asked for: a later push of it went through.", branchOf(ref)), r.ID+":stale"))
	}
	return errors.Join(errs...)
}

// LoginWorked closes the GitHub login requests of the sessions whose home is
// member's, after a forward or forge call with member's login succeeded.
func (s *Service) LoginWorked(ctx context.Context, member domain.MemberID) error {
	closed, err := s.store.CloseCarryLoginRequests(ctx, member, s.now())
	if err != nil {
		return fmt.Errorf("carry: close GitHub login requests: %w", err)
	}
	var errs []error
	for _, r := range closed {
		errs = append(errs,
			s.sessions.HideRequest(ctx, r.RunID, r.ID),
			s.sessions.Message(ctx, r.RunID, "GitHub is connected again; push again.", r.ID+":connected"))
	}
	return errors.Join(errs...)
}

func (s *Service) withdrawClosed(ctx context.Context, run domain.RunID) error {
	gone, err := s.store.WithdrawCarryRequests(ctx, run, s.now())
	if err != nil {
		return fmt.Errorf("carry: withdraw requests of %s: %w", run, err)
	}
	var errs []error
	for _, r := range gone {
		errs = append(errs, s.sessions.HideRequest(ctx, run, r.ID))
	}
	return errors.Join(errs...)
}

// Refuse records r and hands it to the refusal sink.
func (s *Service) Refuse(ctx context.Context, r Refusal) (Refusal, error) {
	row := store.CarryRefusal{
		RunID: r.RunID, TreeRoot: r.TreeRoot, WorkspaceID: r.WorkspaceID, Kind: string(r.Kind),
		Ref: r.Ref, Old: r.Old, New: r.New, Message: r.Message, At: cmp.Or(r.At, s.now()),
	}
	if row.TreeRoot == "" {
		root, _, err := s.store.CarryTreeOwner(ctx, r.RunID)
		if err != nil {
			return r, fmt.Errorf("carry: record refusal: %w", err)
		}
		row.TreeRoot = root
	}
	if err := s.store.InsertCarryRefusal(ctx, &row); err != nil {
		return r, fmt.Errorf("carry: record refusal: %w", err)
	}
	r.ID, r.TreeRoot, r.At = row.ID, row.TreeRoot, row.At
	if s.sink != nil {
		if err := s.sink.Refused(ctx, r); err != nil {
			return r, fmt.Errorf("carry: report refusal %s: %w", r.ID, err)
		}
	}
	return r, nil
}

func rowOf(r Request) store.CarryRequest {
	return store.CarryRequest{
		ID: r.ID, RunID: r.RunID, WorkspaceID: r.WorkspaceID, Kind: string(r.Kind), Ref: r.Ref, Old: r.Old, New: r.New,
		PRNumber: r.PRNumber, State: string(r.State), CreatedAt: r.CreatedAt, DecidedAt: r.DecidedAt,
		DecidedBy: r.DecidedBy, DecidedDevice: string(r.DecidedDevice), Result: r.Result,
	}
}

func requestOf(r *store.CarryRequest) Request {
	return Request{
		ID: r.ID, RunID: r.RunID, WorkspaceID: r.WorkspaceID, Kind: RequestKind(r.Kind), Ref: r.Ref, Old: r.Old, New: r.New,
		PRNumber: r.PRNumber, State: RequestState(r.State), CreatedAt: r.CreatedAt, DecidedAt: r.DecidedAt,
		DecidedBy: r.DecidedBy, DecidedDevice: domain.DeviceID(r.DecidedDevice), Result: r.Result,
	}
}
