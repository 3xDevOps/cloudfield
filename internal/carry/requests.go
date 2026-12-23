package carry

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// A carry request is shown as the input request domain.CarrySessionID
// describes.
const (
	RequestSessionID = domain.CarrySessionID
	RequestPrefix    = domain.CarryRequestPrefix
	RefusalPrefix    = "crf-"
)

// rewriteWindow is how long an allowed force push may be pushed.
const rewriteWindow = time.Hour

// mergeCommand is the command a carried session merges with.
const mergeCommand = coordhooks.NewCLI + " pr merge"

// within words d as a deadline from now: "within the hour".
func within(d time.Duration) string {
	if d == time.Hour {
		return "within the hour"
	}
	return fmt.Sprintf("within %d minutes", d/time.Minute)
}

// RequestKind is what a carried session asks its person to decide.
type RequestKind string

const (
	RequestForcePush   RequestKind = "force_push"
	RequestMerge       RequestKind = "merge"
	RequestGitHubLogin RequestKind = "github_login"
	RequestPublish     RequestKind = "publish"
	RequestProtected   RequestKind = "protected"
	// RequestStart asks to start a session that cannot start carried,
	// with its owner's GitHub login; Result holds the reason.Reason.
	RequestStart RequestKind = "unconfined_start"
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

// Request is one row of carry_requests. A merge request names the pull
// request it was raised for: Repository, PRNumber, Head, Base, the Login
// that merges and the MergeMethod. Rewritten is the number of commits a
// force push rewrites, shown in its title and not stored.
type Request struct {
	ID            string
	RunID         domain.RunID
	WorkspaceID   domain.WorkspaceID
	Kind          RequestKind
	Ref           string
	Old           string
	New           string
	PRNumber      int
	Repository    string
	Head          string
	Base          string
	Login         string
	MergeMethod   string
	Rewritten     int
	Kept          bool // a force push to a branch Cloudfield keeps, in a workspace with no GitHub origin
	State         RequestState
	CreatedAt     time.Time
	DecidedAt     time.Time
	DecidedBy     domain.MemberID
	DecidedDevice domain.DeviceID
	Result        string
	// Failed is, on a start request, the error of the start its owner
	// allowed before that failed.
	Failed string
}

// RefusalKind is the rule a carried session's action was refused by.
type RefusalKind string

const (
	RefuseRef              RefusalKind = "ref"
	RefuseTag              RefusalKind = "tag"
	RefuseDelete           RefusalKind = "delete"
	RefusePushOption       RefusalKind = "push_option"
	RefuseRewrite          RefusalKind = "rewrite"
	RefuseStale            RefusalKind = "stale"
	RefuseWorkflow         RefusalKind = "workflow"
	RefuseDefaultBranch    RefusalKind = "default_branch"
	RefuseForeignBranch    RefusalKind = "foreign_branch"
	RefuseForgeRefused     RefusalKind = "forge_refused"
	RefuseForgeUnreachable RefusalKind = "forge_unreachable"
	RefuseNoLogin          RefusalKind = "no_login"
	RefuseMail             RefusalKind = "mail"
	RefuseMemory           RefusalKind = "memory"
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
	// ShowRequest makes request id, waiting since since, a Needs you item
	// of run for member to, pushed to them at once. Showing an item already
	// showing changes nothing and pushes nothing.
	ShowRequest(ctx context.Context, run domain.RunID, id, title string, to domain.MemberID, since time.Time) error
	// HideRequest closes the item ShowRequest made.
	HideRequest(ctx context.Context, run domain.RunID, id string) error
	// Message sends text to the session from Cloudfield; key makes a retry
	// send nothing more.
	Message(ctx context.Context, run domain.RunID, text, key string) error
	// Note writes a timeline note on run by member; agentNamed marks one
	// that names what run's agent chose (events.TimelinePayload AgentNamed).
	Note(ctx context.Context, run domain.RunID, by domain.MemberID, text string, agentNamed bool) error
}

// Merger merges the pull request an allowed merge request names, with the
// login of the session tree's owner, and returns the forge's result line.
type Merger interface {
	MergePR(ctx context.Context, r Request) (string, error)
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

// Answers are the labels of the two answers to a request of kind: allow,
// which only the owner of the session's tree may give, and not now.
func Answers(kind RequestKind) (allow, deny string) {
	allow, deny = "Allow", "Not now"
	switch kind {
	case RequestForcePush:
		allow, deny = "Force push", "Keep history"
	case RequestMerge:
		allow = "Merge"
	case RequestGitHubLogin:
		allow = "Connect GitHub"
	case RequestPublish, RequestProtected:
		allow = "Publish myself"
	case RequestStart:
		allow, deny = "Start with my GitHub login", "Keep it stopped"
	}
	return allow, deny
}

// RequestTitle is the Needs you title of r, raised by session (its title or
// id).
func RequestTitle(r Request, session string) string {
	branch := branchOf(r.Ref)
	switch r.Kind {
	case RequestForcePush:
		to := "GitHub"
		switch {
		case r.Kept:
			to = "Cloudfield"
			if r.Repository != "" {
				to = r.Repository + " in Cloudfield"
			}
		case r.Repository != "":
			to = r.Repository + " on GitHub"
		}
		pair := short(r.Old) + ".." + short(r.New)
		if r.Rewritten > 0 {
			return fmt.Sprintf("Force-push %s to %s (%s, %d commits rewritten)", branch, to, pair, r.Rewritten)
		}
		return fmt.Sprintf("Force-push %s to %s (%s, history rewritten)", branch, to, pair)
	case RequestMerge:
		title := fmt.Sprintf("Merge %s#%d", r.Repository, r.PRNumber)
		if r.Head != "" {
			title += " at " + short(r.Head)
		}
		title += " into " + r.Base
		var how []string
		if r.MergeMethod != "" {
			how = append(how, r.MergeMethod)
		}
		if r.Login != "" {
			how = append(how, "as "+r.Login)
		}
		if len(how) > 0 {
			title += " (" + strings.Join(how, ", ") + ")"
		}
		return title
	case RequestPublish:
		return fmt.Sprintf("Publish %s: %s kept it here", branch, session)
	case RequestProtected:
		return fmt.Sprintf("Publish %s: GitHub protects it from %s's push", branch, session)
	case RequestStart:
		question, why, failed := startParts(r, session)
		title := question + " " + why
		if failed != "" {
			title += fmt.Sprintf(" The start you allowed before failed: %s.", strings.TrimSuffix(failed, "."))
		}
		return title
	}
	return fmt.Sprintf("Connect GitHub so %s can push %s", session, branch)
}

// StartParts are the parts of start request r's title, raised by run: the
// question, why the session cannot start carried, and the error of the
// start its owner allowed before, empty when none failed.
func StartParts(r Request, run *domain.Run) (question, why, failed string) {
	return startParts(r, sessionName(run))
}

func startParts(r Request, session string) (question, why, failed string) {
	return fmt.Sprintf("Start \"%s\" as an ordinary session, with your GitHub login?", session),
		fmt.Sprintf("It cannot start as a carried session: %s.", reason.Reason(r.Result).Words()), r.Failed
}

// kept reports whether force push r goes to a branch Cloudfield keeps,
// read from its workspace's origin.
func (s *Service) kept(ctx context.Context, r Request) (bool, error) {
	if r.Kind != RequestForcePush {
		return false, nil
	}
	ws, err := s.store.GetWorkspace(ctx, r.WorkspaceID)
	if err != nil {
		return false, fmt.Errorf("carry: read workspace %s: %w", r.WorkspaceID, err)
	}
	_, github := GitHubRepository(ws.Origin)
	return !github, nil
}

func short(commit string) string { return commit[:min(len(commit), 7)] }

func branchOf(ref string) string { return strings.TrimPrefix(ref, "refs/heads/") }

func sessionName(run *domain.Run) string { return cmp.Or(run.Title, string(run.ID)) }

// Raise records r as waiting and shows it to the owner of the run's
// session tree, who may allow it. Except for a merge, a waiting request of
// the same run, workspace, kind and ref is returned and shown again instead
// of a second one, shown again only where it is not showing. Other commits
// than the waiting request names, a force push's pair or a publish
// request's head, withdraw the waiting one as replaced and are a new
// request, waiting since the first. A merge request withdraws the run's
// waiting merge requests for its pull request as replaced, in the
// transaction that records it; hiding or announcing those once it is
// recorded is logged when it fails, as the new request stands. A start
// request is stored only when the run's newest start request neither waits
// for the same reason nor is an allowance within startWindow not taken;
// that allowance is returned, not shown, as nothing waits on the owner, and
// the session is started to take it. One that waits for another reason is
// withdrawn as replaced by the new request, waiting since the first.
func (s *Service) Raise(ctx context.Context, r Request) (string, error) {
	run, err := s.sessions.Run(ctx, r.RunID)
	if err != nil {
		return "", fmt.Errorf("carry: raise %s: read session %s: %w", r.Kind, r.RunID, err)
	}
	_, owner, err := s.store.CarryTreeOwner(ctx, r.RunID)
	if err != nil {
		return "", fmt.Errorf("carry: raise %s: %w", r.Kind, err)
	}
	r.WorkspaceID = cmp.Or(r.WorkspaceID, run.WorkspaceID)
	row := rowOf(r)
	waiting, err := (*store.CarryRequest)(nil), store.ErrNotFound
	if r.Kind != RequestMerge && r.Kind != RequestStart {
		waiting, err = s.store.WaitingCarryRequest(ctx, row)
	}
	switch {
	case r.Kind == RequestStart:
		row.CreatedAt = s.now()
		_, replaced, rerr := s.store.RaiseCarryStart(ctx, &row, s.now().Add(-startWindow))
		if rerr != nil {
			return "", fmt.Errorf("carry: raise %s: %w", r.Kind, rerr)
		}
		if RequestState(row.State) == RequestAllowed {
			return row.ID, s.startAllowance(ctx, r.RunID)
		}
		if replaced != "" {
			if err = s.sessions.HideRequest(ctx, r.RunID, replaced); err != nil {
				return "", fmt.Errorf("carry: raise %s: %w", r.Kind, err)
			}
		}
	case r.Kind == RequestMerge:
		row.CreatedAt = s.now()
		gone, rerr := s.store.ReplaceCarryMerges(ctx, &row, MergesReplaced, s.now())
		if rerr != nil {
			return "", fmt.Errorf("carry: raise %s: %w", r.Kind, rerr)
		}
		if werr := s.withdrawn(ctx, r.RunID, gone, MergesReplaced, r.PRNumber); werr != nil {
			slog.Warn("carry: hide the merge requests a new one replaced", "run", r.RunID, "request", row.ID, "error", werr)
		}
	case err == nil && (r.Kind == RequestForcePush && r.Old != waiting.Old || r.New != "" && r.New != waiting.New):
		// An answer allows the commits its item showed: other commits are
		// a new request, waiting since the first.
		row.CreatedAt = waiting.CreatedAt
		if err = s.store.ReplaceCarryRequest(ctx, waiting.ID, &row, s.now()); err != nil {
			return "", fmt.Errorf("carry: raise %s: %w", r.Kind, err)
		}
		if err = s.sessions.HideRequest(ctx, r.RunID, waiting.ID); err != nil {
			return "", fmt.Errorf("carry: raise %s: %w", r.Kind, err)
		}
	case err == nil:
		row = *waiting
	case errors.Is(err, store.ErrNotFound):
		row.CreatedAt = s.now()
		if err = s.store.CreateCarryRequest(ctx, &row); err != nil {
			return "", fmt.Errorf("carry: raise %s: %w", r.Kind, err)
		}
	default:
		return "", fmt.Errorf("carry: raise %s: %w", r.Kind, err)
	}
	shown := requestOf(&row)
	shown.Rewritten = r.Rewritten
	if shown.Kept, err = s.kept(ctx, shown); err != nil {
		return row.ID, fmt.Errorf("carry: show request %s: %w", row.ID, err)
	}
	if err = s.show(ctx, run, shown, owner); err != nil {
		return row.ID, err
	}
	return row.ID, nil
}

// startAllowance starts run, held though its owner's allowance of its
// newest start request stands and no start took it: the start takes it.
func (s *Service) startAllowance(ctx context.Context, run domain.RunID) error {
	if s.starter == nil {
		return nil
	}
	if err := s.starter.StartAgain(ctx, run); err != nil {
		return fmt.Errorf("carry: start session %s: %w", run, err)
	}
	return nil
}

// show shows waiting request r of run to owner, then hides it again when
// its row no longer waits: a withdrawal or an answer stored before the
// item was shown hid nothing, as there was nothing yet to hide.
func (s *Service) show(ctx context.Context, run *domain.Run, r Request, owner domain.MemberID) error {
	if err := s.sessions.ShowRequest(ctx, run.ID, r.ID, RequestTitle(r, sessionName(run)), owner, ShownSince(run, r.Kind, r.CreatedAt)); err != nil {
		return fmt.Errorf("carry: show request %s: %w", r.ID, err)
	}
	row, err := s.store.GetCarryRequest(ctx, r.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("carry: read request %s: %w", r.ID, err)
	}
	if err == nil && RequestState(row.State) == RequestWaiting {
		return nil
	}
	if err = s.sessions.HideRequest(ctx, run.ID, r.ID); err != nil {
		return fmt.Errorf("carry: close request %s: %w", r.ID, err)
	}
	return nil
}

// RequestMerge raises a merge request for the pull request m names.
func (s *Service) RequestMerge(ctx context.Context, run domain.Run, ws domain.WorkspaceID, m Request) (string, error) {
	m.RunID, m.WorkspaceID, m.Kind = run.ID, ws, RequestMerge
	return s.Raise(ctx, m)
}

// RequestLogin raises a request to connect GitHub for run's branch; cause
// is the error that showed the login is missing.
func (s *Service) RequestLogin(ctx context.Context, run domain.Run, cause error) (string, error) {
	r := Request{RunID: run.ID, WorkspaceID: run.WorkspaceID, Kind: RequestGitHubLogin, Ref: "refs/heads/" + run.Branch}
	if cause != nil {
		r.Result = cause.Error()
	}
	return s.Raise(ctx, r)
}

// Owner returns the member who may allow run's requests and lift its
// tree: the owner of its session tree.
func (s *Service) Owner(ctx context.Context, run domain.RunID) (domain.MemberID, error) {
	_, owner, err := s.store.CarryTreeOwner(ctx, run)
	if err != nil {
		return "", fmt.Errorf("carry: read the session tree of %s: %w", run, err)
	}
	return owner, nil
}

// Decide answers request id for by. Only the owner of the session tree,
// whose GitHub login the request uses, may allow, and only they answer a
// request to start the session at all. They allow a force push, a merge or
// a start only from a signed-in device, and keep a session stopped from
// anywhere. Anyone the caller lets
// steer the session may deny another request. A request of a closed
// session is withdrawn.
func (s *Service) Decide(ctx context.Context, runID domain.RunID, id string, allow bool, by Caller) (Request, error) {
	const method = "run.input.respond"
	if !by.Person {
		return Request{}, refused(ErrNotPerson, "%s: a person answers this in Cloudfield, not a connector or the Assistant", method)
	}
	row, err := s.store.GetCarryRequest(ctx, id)
	if err == nil && row.RunID != runID {
		err = store.ErrNotFound
	}
	if err != nil {
		return Request{}, fmt.Errorf("carry: read request %s of session %s: %w", id, runID, err)
	}
	run, err := s.sessions.Run(ctx, row.RunID)
	if err != nil {
		return Request{}, fmt.Errorf("carry: read session %s: %w", row.RunID, err)
	}
	if run.Status.Terminal() {
		if err = s.WithdrawClosed(ctx, run.ID); err != nil {
			return Request{}, err
		}
		return Request{}, refused(ErrClosed, "session %s is closed, so its request was withdrawn", run.ID)
	}
	if RequestKind(row.Kind) == RequestStart && !domain.CarriedRefusal(run.Reason) {
		if err = s.WithdrawStarts(ctx, run.ID); err != nil {
			return Request{}, err
		}
		return Request{}, refused(ErrNotWaiting, "%s: request %s no longer waits", method, id)
	}
	owner, err := s.Owner(ctx, run.ID)
	if err != nil {
		return Request{}, err
	}
	if (allow || RequestKind(row.Kind) == RequestStart) && by.Member != owner {
		name, nameErr := s.sessions.Name(ctx, owner)
		if nameErr != nil {
			return Request{}, fmt.Errorf("carry: read member %s: %w", owner, nameErr)
		}
		return Request{}, refused(ErrNotOwner, "%s: permission denied: allowing this needs %s, whose GitHub login it uses", method, name)
	}
	if allow && by.Device == "" {
		switch RequestKind(row.Kind) {
		case RequestStart:
			return Request{}, refused(ErrNotPerson, "%s: only you can start this session with your GitHub login, from the Cloudfield app or the cloudfield CLI on a signed-in device", method)
		case RequestForcePush:
			return Request{}, refused(ErrNotPerson, "%s: only you can allow a carried session's force push, from the Cloudfield app or the cloudfield CLI on a signed-in device", method)
		case RequestMerge:
			return Request{}, refused(ErrNotPerson, "%s: only you can allow a carried session's merge, from the Cloudfield app or the cloudfield CLI on a signed-in device", method)
		}
	}
	if allow && RequestKind(row.Kind) == RequestGitHubLogin {
		return Request{}, refused(ErrConnectFirst, "%s: connect GitHub in Cloudfield; this request closes when the session's next push goes through", method)
	}
	state := RequestDenied
	if allow {
		state = RequestAllowed
	}
	if err = s.store.DecideCarryRequest(ctx, id, string(state), by.Member, string(by.Device), s.now()); err != nil {
		if errors.Is(err, store.ErrConflict) {
			if now, getErr := s.store.GetCarryRequest(ctx, id); getErr == nil && now.Result == ResultReplaced {
				return Request{}, refused(ErrNotWaiting, "%s: request %s was replaced by a newer request; answer that one", method, id)
			}
			return Request{}, refused(ErrNotWaiting, "%s: request %s no longer waits", method, id)
		}
		return Request{}, fmt.Errorf("carry: decide request %s: %w", id, err)
	}
	row.State, row.DecidedBy, row.DecidedDevice = string(state), by.Member, string(by.Device)
	// The decision is carried out before its item goes, so an item that
	// fails to go never leaves an allowed request undone.
	decided, err := s.decided(ctx, run, requestOf(row), by.Member)
	if hideErr := s.sessions.HideRequest(ctx, run.ID, id); hideErr != nil {
		err = errors.Join(err, fmt.Errorf("carry: close request %s: %w", id, hideErr))
	}
	return decided, err
}

// decided tells the session and the timeline what by decided on r, and
// merges an allowed merge.
func (s *Service) decided(ctx context.Context, run *domain.Run, r Request, by domain.MemberID) (Request, error) {
	name, err := s.sessions.Name(ctx, by)
	if err != nil {
		return r, fmt.Errorf("carry: read member %s: %w", by, err)
	}
	branch := branchOf(r.Ref)
	allowed := r.State == RequestAllowed
	var message, note string
	// asks is set for a decision that leaves the agent work to do.
	asks := r.Kind == RequestForcePush
	switch {
	case r.Kind == RequestForcePush && allowed:
		message = fmt.Sprintf("%s allowed the force push of %s; push again with git push --force-with-lease origin HEAD:%s %s.", name, branch, branch, within(rewriteWindow))
		note = fmt.Sprintf("%s allowed the force push of %s (%s..%s).", name, branch, r.Old, r.New)
	case r.Kind == RequestForcePush:
		message = fmt.Sprintf("%s kept the history of %s; add commits on top instead.", name, branch)
		note = message
	case r.Kind == RequestMerge && allowed:
		var why string
		r, message, why = s.mergeAllowed(ctx, r)
		note = fmt.Sprintf("%s merged #%d for this session.", name, r.PRNumber)
		switch r.State {
		case RequestFailed:
			asks = true
			note = fmt.Sprintf("%s allowed merging #%d; the merge failed: %s", name, r.PRNumber, r.Result)
		case RequestWithdrawn:
			note = fmt.Sprintf("%s allowed merging #%d; %s", name, r.PRNumber, why)
		}
	case r.Kind == RequestMerge:
		message = fmt.Sprintf("%s did not merge #%d; leave it for them to merge.", name, r.PRNumber)
		note = message
	case (r.Kind == RequestPublish || r.Kind == RequestProtected) && allowed:
		r.State, r.Result = RequestDone, "publishes it themselves"
		if err := s.store.FinishCarryRequest(ctx, r.ID, string(RequestAllowed), string(r.State), r.Result); err != nil {
			return r, fmt.Errorf("carry: finish request %s: %w", r.ID, err)
		}
		message = fmt.Sprintf("%s will publish %s themselves.", name, branch)
		note = message
	case r.Kind == RequestPublish || r.Kind == RequestProtected:
		message = fmt.Sprintf("%s is not publishing %s now; it stays in Cloudfield.", name, branch)
		note = message
	case r.Kind == RequestStart && allowed:
		return r, s.startAllowed(ctx, run, r, name, by)
	case r.Kind == RequestStart:
		return r, s.sessions.Note(ctx, run.ID, by, fmt.Sprintf("%s kept this session stopped.", name), false)
	default:
		message = fmt.Sprintf("%s did not connect GitHub now; your push waits until they do.", name)
		note = message
	}
	key := r.ID + ":" + string(r.State)
	if asks {
		key = domain.DecisionMailPrefix + key
	}
	return r, errors.Join(
		s.sessions.Message(ctx, run.ID, message, key),
		s.sessions.Note(ctx, run.ID, by, note, true))
}

// mergeAllowed merges r and gives the session's message; why is the cause
// of a withdrawn merge, worded for the note.
func (s *Service) mergeAllowed(ctx context.Context, r Request) (_ Request, message, why string) {
	result, err := "", errors.New("this server cannot merge for a carried session")
	if s.merger != nil {
		result, err = s.merger.MergePR(ctx, r)
	}
	switch {
	case errors.Is(err, reason.ErrShownChanged):
		r.State, r.Result = RequestWithdrawn, err.Error()
		message = fmt.Sprintf("#%d changed after it was shown, so it was not merged; it waits for a new answer.", r.PRNumber)
		why = "it changed after it was shown, so it waits for a new answer."
	case errors.Is(err, reason.ErrAlreadyMerged):
		r.State, r.Result = RequestWithdrawn, err.Error()
		message = fmt.Sprintf("#%d is already merged.", r.PRNumber)
		why = "it was already merged."
	case errors.Is(err, reason.ErrTargetGone):
		r.State, r.Result = RequestWithdrawn, err.Error()
		message = fmt.Sprintf("#%d was not merged: %s", r.PRNumber, err)
		why = "it was not merged: " + err.Error()
	case err != nil:
		r.State, r.Result = RequestFailed, err.Error()
	default:
		r.State, r.Result = RequestDone, result
	}
	if finishErr := s.store.FinishCarryRequest(ctx, r.ID, string(RequestAllowed), string(r.State), r.Result); finishErr != nil {
		r.Result += "; " + finishErr.Error()
	}
	switch r.State {
	case RequestFailed:
		message = fmt.Sprintf("Merging #%d failed: %s", r.PRNumber, r.Result)
	case RequestDone:
		message = fmt.Sprintf("#%d merged: %s", r.PRNumber, r.Result)
	}
	return r, message, why
}

// ForcePushAllowed reports whether a force push of ref in repository from
// old to new was allowed within the hour.
func (s *Service) ForcePushAllowed(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, repository, ref, old, new string) (bool, error) {
	id, err := s.store.AllowedCarryRewrite(ctx, run, ws, repository, ref, old, new, s.now().Add(-rewriteWindow))
	if err != nil {
		return false, fmt.Errorf("carry: read allowed force pushes: %w", err)
	}
	return id != "", nil
}

// ForcePushed uses up the allowance of a force push of ref from old to new
// once the push went through.
func (s *Service) ForcePushed(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, repository, ref, old, new string) error {
	id, err := s.store.ConsumeCarryRewrite(ctx, run, ws, repository, ref, old, new, s.now().Add(-rewriteWindow))
	if err != nil {
		return fmt.Errorf("carry: record the force push: %w", err)
	}
	if id == "" {
		return fmt.Errorf("carry: the force push of %s from %s is no longer allowed", branchOf(ref), old)
	}
	return nil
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

// LoginWorked closes the GitHub login requests of the session trees member
// owns, after a forward or forge call with member's login succeeded.
func (s *Service) LoginWorked(ctx context.Context, member domain.MemberID) error {
	closed, err := s.store.CloseCarryLoginRequests(ctx, member, s.now())
	if err != nil {
		return fmt.Errorf("carry: close GitHub login requests: %w", err)
	}
	var errs []error
	for _, r := range closed {
		errs = append(errs,
			s.sessions.HideRequest(ctx, r.RunID, r.ID),
			s.sessions.Message(ctx, r.RunID, "GitHub is connected again; push again.", domain.DecisionMailPrefix+r.ID+":connected"))
	}
	return errors.Join(errs...)
}

// Why merge requests are withdrawn by WithdrawMerges.
const (
	MergesMerged   = "merged"
	MergesReplaced = ResultReplaced
)

// ResultReplaced is the result of a request withdrawn for a newer one.
const ResultReplaced = "replaced"

// WithdrawMerges withdraws run's waiting merge requests for pull request
// number in repository, all but keep, because of result: MergesMerged when
// the pull request was merged, MergesReplaced when a newer request stands.
// The session is told of each.
func (s *Service) WithdrawMerges(ctx context.Context, run domain.RunID, repository string, number int, keep, result string) error {
	gone, err := s.store.WithdrawCarryMerges(ctx, run, repository, number, keep, result, s.now())
	if err != nil {
		return fmt.Errorf("carry: withdraw merge requests of %s#%d: %w", repository, number, err)
	}
	return s.withdrawn(ctx, run, gone, result, number)
}

// withdrawn hides the merge requests gone of pull request number and says
// in run why they were withdrawn.
func (s *Service) withdrawn(ctx context.Context, run domain.RunID, gone []store.CarryRequest, result string, number int) error {
	why := "#%d is merged"
	if result == MergesReplaced {
		why = "a newer request for #%d replaces it"
	}
	var errs []error
	for _, r := range gone {
		errs = append(errs,
			s.sessions.HideRequest(ctx, run, r.ID),
			s.sessions.Message(ctx, run, fmt.Sprintf("Merge request %s is withdrawn: "+why+".", r.ID, number), r.ID+":"+result))
	}
	return errors.Join(errs...)
}

// WithdrawClosed withdraws the requests of run, which ended.
func (s *Service) WithdrawClosed(ctx context.Context, run domain.RunID) error {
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

// Get reads request id.
func (s *Service) Get(ctx context.Context, id string) (Request, error) {
	row, err := s.store.GetCarryRequest(ctx, id)
	if err != nil {
		return Request{}, fmt.Errorf("carry: read request %s: %w", id, err)
	}
	return requestOf(row), nil
}

// Waiting returns the waiting requests of run, or of every run when run is
// empty, oldest first.
func (s *Service) Waiting(ctx context.Context, run domain.RunID) ([]Request, error) {
	rows, err := s.store.WaitingCarryRequestsOf(ctx, run)
	if err != nil {
		return nil, fmt.Errorf("carry: read waiting requests: %w", err)
	}
	out := make([]Request, len(rows))
	for i := range rows {
		out[i] = requestOf(&rows[i])
	}
	return out, nil
}

// ShowWaiting shows every waiting request again, as the server does when it
// starts; a request of a session that ended is withdrawn.
func (s *Service) ShowWaiting(ctx context.Context) error {
	waiting, err := s.Waiting(ctx, "")
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range waiting {
		run, err := s.sessions.Run(ctx, r.RunID)
		if err != nil {
			errs = append(errs, fmt.Errorf("carry: read session %s: %w", r.RunID, err))
			continue
		}
		if run.Status.Terminal() {
			errs = append(errs, s.WithdrawClosed(ctx, run.ID))
			continue
		}
		owner, err := s.Owner(ctx, run.ID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if r.Kept, err = s.kept(ctx, r); err != nil {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, s.show(ctx, run, r, owner))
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

// ShownSince is when a request of kind, raised at created, waits since on
// Needs you: a start request since its run's current hold began,
// whichever held start raised it and whenever it was written.
func ShownSince(run *domain.Run, kind RequestKind, created time.Time) time.Time {
	if held := run.HeldSince(); kind == RequestStart && held != nil {
		return *held
	}
	return created
}

func rowOf(r Request) store.CarryRequest {
	return store.CarryRequest{
		ID: r.ID, RunID: r.RunID, WorkspaceID: r.WorkspaceID, Kind: string(r.Kind), Ref: r.Ref, Old: r.Old, New: r.New,
		PRNumber: r.PRNumber, Repository: r.Repository, Head: r.Head, Base: r.Base, Login: r.Login, MergeMethod: r.MergeMethod,
		State: string(r.State), CreatedAt: r.CreatedAt, DecidedAt: r.DecidedAt,
		DecidedBy: r.DecidedBy, DecidedDevice: string(r.DecidedDevice), Result: r.Result, Failed: r.Failed,
	}
}

func requestOf(r *store.CarryRequest) Request {
	return Request{
		ID: r.ID, RunID: r.RunID, WorkspaceID: r.WorkspaceID, Kind: RequestKind(r.Kind), Ref: r.Ref, Old: r.Old, New: r.New,
		PRNumber: r.PRNumber, Repository: r.Repository, Head: r.Head, Base: r.Base, Login: r.Login, MergeMethod: r.MergeMethod,
		State: RequestState(r.State), CreatedAt: r.CreatedAt, DecidedAt: r.DecidedAt,
		DecidedBy: r.DecidedBy, DecidedDevice: domain.DeviceID(r.DecidedDevice), Result: r.Result, Failed: r.Failed,
	}
}
