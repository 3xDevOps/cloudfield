package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/forgewrite"
	githubservice "github.com/3xDevOps/cloudfield/internal/github"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runrepo"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// CarryRuns is the carry service as a confined session's forge writes read
// and raise it.
type CarryRuns interface {
	// Confined reports whether the run's newest sandbox started confined.
	Confined(ctx context.Context, run domain.RunID) (bool, error)
	// Forwarded is the head last forwarded for branch and the GitHub
	// repository it went to; both empty when none was, and repository empty
	// for a branch kept on the server.
	Forwarded(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, branch string) (head, repository string, err error)
	// Lifted reports whether the run's tree may merge without asking.
	Lifted(ctx context.Context, run domain.RunID) (bool, error)
	// RequestMerge and RequestLogin raise a request to the run's person and
	// return its id.
	RequestMerge(ctx context.Context, run domain.Run, ws domain.WorkspaceID, m carry.Request) (string, error)
	RequestLogin(ctx context.Context, run domain.Run, cause error) (string, error)
	// Owner is the member who owns the run's session tree and answers its
	// requests.
	Owner(ctx context.Context, run domain.RunID) (domain.MemberID, error)
	// WhileLifted runs fn under the lock a lift and its undo take, only
	// while the run is confined and its tree lifted, and reports whether fn
	// ran.
	WhileLifted(ctx context.Context, run domain.RunID, fn func(context.Context) error) (bool, error)
	// WithdrawMerges withdraws the run's waiting merge requests for pull
	// request number in repository, all but keep, because of result
	// (carry.MergesMerged or carry.MergesReplaced).
	WithdrawMerges(ctx context.Context, run domain.RunID, repository string, number int, keep, result string) error
	// Waiting is the run's requests that wait for an answer.
	Waiting(ctx context.Context, run domain.RunID) ([]carry.Request, error)
}

// ForgeWriter is forgewrite.Service as the server calls it.
type ForgeWriter interface {
	CreatePR(ctx context.Context, t forgewrite.Target, title, body string, draft bool) (forgewrite.PR, error)
	MergePR(ctx context.Context, t forgewrite.Target, number int, method, expectedHead string) (forgewrite.PR, error)
}

// confined reports whether run's forge calls go through the server.
func (s *Server) confined(ctx context.Context, run domain.RunID) (bool, error) {
	if s.cfg.Services.Carry == nil || s.cfg.Services.ForgeWrite == nil {
		return false, nil
	}
	return s.cfg.Services.Carry.Confined(ctx, run)
}

// SessionPR answers a confined session's own carry.pr methods.
func (s *Server) SessionPR(ctx context.Context, run domain.Run, method string, raw json.RawMessage) (any, error) {
	confined, err := s.confined(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	if !confined {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + ": this session is not carried; use gh in this session"}
	}
	switch method {
	case protocol.MethodCarryPRCreate:
		var p protocol.CarryPRCreateParams
		if perr := decodeRunRepo(raw, &p); perr != nil {
			return nil, perr
		}
		repo, target, err := s.carryTarget(ctx, run, p.Repo, p.Base)
		if err != nil {
			return nil, carryMethodError(method, err)
		}
		pr, err := s.carryCreate(ctx, method, run, repo, target, p.Head, p.Title, p.Body, p.Draft)
		if err != nil {
			return nil, s.carryForgeError(ctx, method, repo, err)
		}
		return protocol.CarryPRResult{Repo: p.Repo, Repository: target.Repository, Number: pr.Number, URL: pr.URL, State: pr.State, HeadOID: pr.HeadOID, Created: pr.Created}, nil
	case protocol.MethodCarryPRView:
		var p protocol.CarryPRViewParams
		if perr := decodeRunRepo(raw, &p); perr != nil {
			return nil, perr
		}
		repo, err := repoView(&run, p.Repo)
		if err != nil {
			return nil, err
		}
		pr, _, snap, err := s.carrySnapshot(ctx, method, run, repo)
		if err != nil {
			return nil, s.carryForgeError(ctx, method, repo, err)
		}
		result := protocol.CarryPRResult{Repo: p.Repo, Repository: pr.Repository, Number: pr.Number, URL: cmp.Or(snap.URL, pr.URL), State: snap.State, HeadOID: snap.HeadSHA}
		if p.Checks {
			result.Checks, _, _ = snapshotFeedback(snap, protocol.MaxRunPRFeedbackEntries)
		}
		return result, nil
	case protocol.MethodCarryPRMerge:
		var p protocol.CarryPRMergeParams
		if perr := decodeRunRepo(raw, &p); perr != nil {
			return nil, perr
		}
		if err := carryMergeMethod(method, p.Method); err != nil {
			return nil, err
		}
		repo, err := repoView(&run, p.Repo)
		if err != nil {
			return nil, err
		}
		pr, err := s.carryLivePR(ctx, method, run, repo, "", 0)
		if err != nil {
			return nil, carryMethodError(method, err)
		}
		result := protocol.CarryPRResult{Repo: p.Repo, Repository: pr.Repository, Number: pr.Number, URL: pr.URL, State: pr.State}
		shown, already, err := s.carryShown(ctx, run, repo, pr, p.Method)
		if err != nil {
			return nil, s.carryForgeError(ctx, method, repo, err)
		}
		if already {
			s.carryMerged(ctx, run, pr, "")
			result.State = "merged"
			return result, nil
		}
		var merged forgewrite.PR
		ran, err := s.cfg.Services.Carry.WhileLifted(ctx, run.ID, func(ctx context.Context) error {
			var mergeErr error
			merged, mergeErr = s.carryMerge(ctx, run, repo, shown)
			return mergeErr
		})
		if err != nil {
			return nil, s.carryForgeError(ctx, method, repo, err)
		}
		if !ran {
			result.Requested, err = s.carryAskMerge(ctx, run, repo, shown)
			if err != nil {
				return nil, carryMethodError(method, err)
			}
			return result, nil
		}
		s.carryMerged(ctx, run, pr, "")
		result.State, result.HeadOID = merged.State, merged.HeadOID
		return result, nil
	}
	return nil, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + method}
}

// MergeCarriedPR merges, on the server, the pull request of the allowed
// merge request r, which the owner of the session tree allowed, and returns
// the line the session is told. It merges only while the repository,
// number, head, base and login r stored still hold; when they changed, it
// asks again and its error matches forgewrite.ErrShownChanged.
func (s *Server) MergeCarriedPR(ctx context.Context, r carry.Request) (string, error) {
	const method = protocol.MethodCarryPRMerge
	if err := carryNotConnector(ctx, method); err != nil {
		return "", err
	}
	if s.cfg.Services.Carry == nil || s.cfg.Services.ForgeWrite == nil {
		return "", errors.New("this server does not merge for carried sessions")
	}
	if r.Kind != carry.RequestMerge || r.State != carry.RequestAllowed {
		return "", fmt.Errorf("request %s is %s, not an allowed merge", r.ID, r.State)
	}
	if err := s.carryOwnerOnly(ctx, method, r.RunID, r.DecidedBy); err != nil {
		return "", err
	}
	if err := carryMergeMethod(method, r.MergeMethod); err != nil {
		return "", err
	}
	run, err := s.cfg.Store.GetRun(ctx, r.RunID)
	if err != nil {
		return "", err
	}
	repoID := ""
	if r.WorkspaceID != run.WorkspaceID {
		repoID = string(r.WorkspaceID)
	}
	repo, err := repoView(run, repoID)
	if err != nil {
		return "", err
	}
	pr, err := s.carryLivePR(ctx, method, *run, repo, r.Repository, r.PRNumber)
	if err != nil {
		return "", err
	}
	now, merged, err := s.carryShown(ctx, *run, repo, pr, r.MergeMethod)
	if err != nil {
		return "", s.carryForgeError(ctx, method, repo, err)
	}
	if merged {
		s.carryMerged(ctx, *run, pr, r.ID)
		return "", fmt.Errorf("%w: #%d", reason.ErrAlreadyMerged, r.PRNumber)
	}
	if now.Repository != r.Repository || now.PRNumber != r.PRNumber || now.Head != r.Head || now.Base != r.Base || !strings.EqualFold(now.Login, r.Login) {
		return "", s.carryShownAgain(ctx, *run, repo, now, fmt.Sprintf("#%d is now %s into %s by %s", now.PRNumber, now.Head, now.Base, now.Login))
	}
	done, err := s.carryMerge(ctx, *run, repo, r)
	if errors.Is(err, forgewrite.ErrShownChanged) {
		now, merged, readErr := s.carryShown(ctx, *run, repo, pr, r.MergeMethod)
		if readErr != nil {
			if carryLoginFailed(readErr) {
				return "", s.carryForgeError(ctx, method, repo, readErr)
			}
			return "", fmt.Errorf("%s; reading #%d again failed: %v", err.Error(), r.PRNumber, readErr)
		}
		if merged {
			s.carryMerged(ctx, *run, pr, r.ID)
			return "", fmt.Errorf("%w: #%d", reason.ErrAlreadyMerged, r.PRNumber)
		}
		return "", s.carryShownAgain(ctx, *run, repo, now, err.Error())
	}
	if carryLoginFailed(err) {
		return "", s.carryForgeError(ctx, method, repo, err)
	}
	if err != nil {
		return "", err
	}
	s.carryMerged(ctx, *run, pr, r.ID)
	return fmt.Sprintf("merged #%d into %s", done.Number, done.BaseBranch), nil
}

// carryAskMerge raises a merge request for shown, or returns the one that
// already waits showing the same six fields.
func (s *Server) carryAskMerge(ctx context.Context, run, repo domain.Run, shown carry.Request) (string, error) {
	unlock, err := s.carryAskLock(ctx, run.ID, shown)
	if err != nil {
		return "", err
	}
	defer unlock()
	waiting, err := s.cfg.Services.Carry.Waiting(ctx, run.ID)
	if err != nil {
		return "", err
	}
	for _, r := range waiting {
		if r.Kind == carry.RequestMerge && r.Repository == shown.Repository && r.PRNumber == shown.PRNumber &&
			r.Head == shown.Head && r.Base == shown.Base && r.Login == shown.Login && r.MergeMethod == shown.MergeMethod {
			return r.ID, nil
		}
	}
	return s.carryRaiseMerge(ctx, run, repo, shown)
}

// carryAskLocks holds a lock per carried run and pull request while an ask
// holds or waits for it.
type carryAskLocks struct {
	mu   sync.Mutex
	held map[string]*carryAskLock
}

type carryAskLock struct {
	ctxlock.Mutex
	users int
}

// carryAskLock holds the asks for shown's pull request in run, so a lookup,
// its raise and the withdrawal of the older requests run one at a time.
func (s *Server) carryAskLock(ctx context.Context, run domain.RunID, shown carry.Request) (func(), error) {
	key := fmt.Sprintf("%s %s#%d", run, strings.ToLower(shown.Repository), shown.PRNumber)
	locks := &s.carryAsks
	locks.mu.Lock()
	if locks.held == nil {
		locks.held = map[string]*carryAskLock{}
	}
	lock := locks.held[key]
	if lock == nil {
		lock = &carryAskLock{}
		locks.held[key] = lock
	}
	lock.users++
	locks.mu.Unlock()
	release := func() {
		locks.mu.Lock()
		defer locks.mu.Unlock()
		if lock.users--; lock.users == 0 {
			delete(locks.held, key)
		}
	}
	if err := lock.LockContext(ctx); err != nil {
		release()
		return nil, err
	}
	return func() {
		lock.Unlock()
		release()
	}, nil
}

// carryRaiseMerge withdraws every waiting merge request for shown's pull
// request and then raises one for shown, so one waits per pull request. When
// a waiting one remains after the withdrawal, it raises none and returns the
// error. Its callers hold carryAskLock.
func (s *Server) carryRaiseMerge(ctx context.Context, run, repo domain.Run, shown carry.Request) (string, error) {
	if err := s.cfg.Services.Carry.WithdrawMerges(ctx, run.ID, shown.Repository, shown.PRNumber, "", carry.MergesReplaced); err != nil {
		waiting, werr := s.cfg.Services.Carry.Waiting(ctx, run.ID)
		if werr != nil {
			return "", errors.Join(err, werr)
		}
		for _, r := range waiting {
			if r.Kind == carry.RequestMerge && r.Repository == shown.Repository && r.PRNumber == shown.PRNumber {
				return "", err
			}
		}
		slog.Warn("sshd: withdraw the older merge requests of a pull request", "run", run.ID, "pull_request", shown.PRNumber, "error", err)
	}
	return s.cfg.Services.Carry.RequestMerge(ctx, run, repo.WorkspaceID, shown)
}

// carryShownAgain raises a merge request for what the pull request shows
// now, in place of the one whose tap found it changed. Only once the new
// request is raised does the error match forgewrite.ErrShownChanged, which
// withdraws the old one; otherwise it is a plain error.
func (s *Server) carryShownAgain(ctx context.Context, run, repo domain.Run, now carry.Request, changed string) error {
	unlock, err := s.carryAskLock(ctx, run.ID, now)
	if err != nil {
		return fmt.Errorf("%s; asking again failed: %v", changed, err)
	}
	defer unlock()
	id, err := s.carryRaiseMerge(ctx, run, repo, now)
	if err != nil {
		return fmt.Errorf("%s; asking again failed: %v", changed, err)
	}
	return fmt.Errorf("%w: %s; request %s asks again", forgewrite.ErrShownChanged, changed, id)
}

// carryNotConnector refuses a connector and the Assistant.
func carryNotConnector(ctx context.Context, method string) error {
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	if fromAssistant(ctx) || id.connector != "" {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": a person merges a carried session's pull request in Cloudfield, not a connector or the Assistant"}
	}
	return nil
}

// carryPerson admits only member's own connection: not a connector, not the
// Assistant and not a call that names no member.
func carryPerson(ctx context.Context, method string, member domain.MemberID) error {
	if err := carryNotConnector(ctx, method); err != nil {
		return err
	}
	if id, _ := ctx.Value(connIdentityKey{}).(connIdentity); id.member == "" || id.member != member {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": a person merges a carried session's pull request from their own signed-in connection"}
	}
	return nil
}

// carryMergeMethod refuses a merge method GitHub does not offer.
func carryMergeMethod(method, merge string) error {
	switch merge {
	case "", "merge", "squash", "rebase":
		return nil
	}
	return &protocol.Error{Code: protocol.CodeInvalidParams, Message: method + ": the merge method must be merge, squash or rebase"}
}

// carryMerged withdraws the other waiting merge requests of a pull request
// the server merged.
func (s *Server) carryMerged(ctx context.Context, run domain.Run, pr *store.RunPullRequest, keep string) {
	if err := s.cfg.Services.Carry.WithdrawMerges(ctx, run.ID, pr.Repository, pr.Number, keep, carry.MergesMerged); err != nil {
		slog.Warn("sshd: withdraw the merge requests of a merged pull request", "run", run.ID, "pull_request", pr.Number, "error", err)
	}
}

// carryOwnerOnly refuses a merge of a carried run's pull request to any
// member but the owner of its session tree.
func (s *Server) carryOwnerOnly(ctx context.Context, method string, run domain.RunID, member domain.MemberID) error {
	owner, err := s.cfg.Services.Carry.Owner(ctx, run)
	if err != nil {
		return err
	}
	if member == owner {
		return nil
	}
	name := string(owner)
	if m, memberErr := s.cfg.Store.GetMember(ctx, owner); memberErr == nil && m.DisplayName != "" {
		name = m.DisplayName
	}
	return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": permission denied: only " + name + ", who owns this carried session, merges its pull request"}
}

// carryRepository is the GitHub repository of repo's workspace origin.
func (s *Server) carryRepository(ctx context.Context, repo domain.Run) (string, error) {
	workspace, err := s.cfg.Store.GetWorkspace(ctx, repo.WorkspaceID)
	if err != nil {
		return "", err
	}
	repository, _ := carry.GitHubRepository(workspace.Origin)
	repository = strings.ToLower(repository)
	if repository == "" {
		return "", errors.New("this repository has no GitHub origin, so a person publishes its branch")
	}
	return repository, nil
}

// carryLivePR is the run's recorded pull request in repo, as carryRecorded
// finds it, only while repo's workspace origin is still its GitHub
// repository; otherwise the error matches reason.ErrTargetGone.
func (s *Server) carryLivePR(ctx context.Context, method string, run, repo domain.Run, repository string, number int) (*store.RunPullRequest, error) {
	pr, err := s.carryRecorded(ctx, method, run, repo, repository, number)
	if err != nil {
		return nil, err
	}
	current, err := s.carryRepository(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", reason.ErrTargetGone, err)
	}
	if !strings.EqualFold(current, pr.Repository) {
		return nil, fmt.Errorf("%w: the workspace's GitHub repository is now %s, not %s", reason.ErrTargetGone, current, pr.Repository)
	}
	return pr, nil
}

// carryTarget is the GitHub repository and branches a confined run's forge
// write acts on, from the workspace origin and the run's own branch, with
// the login of the owner of the session tree.
func (s *Server) carryTarget(ctx context.Context, run domain.Run, repoID, base string) (domain.Run, forgewrite.Target, error) {
	repo, err := repoView(&run, repoID)
	if err != nil {
		return repo, forgewrite.Target{}, err
	}
	workspace, err := s.cfg.Store.GetWorkspace(ctx, repo.WorkspaceID)
	if err != nil {
		return repo, forgewrite.Target{}, err
	}
	repository, err := s.carryRepository(ctx, repo)
	if err != nil {
		return repo, forgewrite.Target{}, err
	}
	owner, err := s.cfg.Services.Carry.Owner(ctx, run.ID)
	if err != nil {
		return repo, forgewrite.Target{}, err
	}
	return repo, forgewrite.Target{Repository: repository, HeadBranch: repo.Branch, BaseBranch: cmp.Or(base, repo.BaseBranch, workspace.BaseBranch),
		Member: owner, Run: run.ID}, nil
}

// carryCreate opens the pull request only when head, the commit the
// caller has, is the tip last forwarded to GitHub for the run's branch.
func (s *Server) carryCreate(ctx context.Context, method string, run, repo domain.Run, t forgewrite.Target, head, title, body string, draft bool) (forgewrite.PR, error) {
	if title == "" || len(title) > 512 || !utf8.ValidString(title) || strings.ContainsFunc(title, unicode.IsControl) ||
		len(body) > protocol.MaxRunPRBodyBytes || strings.ContainsRune(body, 0) {
		return forgewrite.PR{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: method + ": the title must be one line of at most 512 bytes and the body at most 32 KiB"}
	}
	forwarded, forwardedTo, err := s.cfg.Services.Carry.Forwarded(ctx, run.ID, repo.WorkspaceID, t.HeadBranch)
	if err != nil {
		return forgewrite.PR{}, err
	}
	if forwarded == "" || forwarded != head || !strings.EqualFold(forwardedTo, t.Repository) {
		return forgewrite.PR{}, &protocol.Error{Code: protocol.CodeInvalidState, Message: method + ": push first: git push origin HEAD:" + t.HeadBranch}
	}
	t.Head = head
	pr, err := s.cfg.Services.ForgeWrite.CreatePR(ctx, t, title, body, draft)
	if errors.Is(err, forgewrite.ErrOtherHead) && pr.Number > 0 {
		s.recordCarryPR(ctx, run, repo, t.Repository, pr, pr.Created)
		return pr, err
	}
	if err != nil {
		return pr, err
	}
	s.recordCarryPR(ctx, run, repo, t.Repository, pr, pr.Created)
	return pr, nil
}

// carryShown is the merge request for pr as it stands now: its head and base
// as GitHub reports them to the login of the owner of the session tree, that
// login, and method; merged reports whether GitHub has merged it already.
func (s *Server) carryShown(ctx context.Context, run, repo domain.Run, pr *store.RunPullRequest, method string) (shown carry.Request, merged bool, err error) {
	owner, err := s.cfg.Services.Carry.Owner(ctx, run.ID)
	if err != nil {
		return carry.Request{}, false, err
	}
	account, snap, err := s.cfg.Services.GitHub.MemberPullRequestSnapshot(ctx, owner, pr.Repository, pr.Number, func(context.Context) error { return nil })
	var reviewsErr *githubservice.ReviewsError
	if err != nil && !errors.As(err, &reviewsErr) {
		return carry.Request{}, false, err
	}
	return carry.Request{RunID: run.ID, WorkspaceID: repo.WorkspaceID, Kind: carry.RequestMerge, Repository: pr.Repository, PRNumber: pr.Number,
		Head: snap.HeadSHA, Base: snap.BaseRef, Login: account.Login, MergeMethod: cmp.Or(method, "squash")}, snap.MergedAt != nil || snap.State == "merged", nil
}

// carryMerge merges what m names with the login of the owner of the session
// tree, the forge checking its head, base and login again at the write.
// Its callers admit only that owner, the owner's allowed request, or the
// lifted session.
func (s *Server) carryMerge(ctx context.Context, run, repo domain.Run, m carry.Request) (forgewrite.PR, error) {
	owner, err := s.cfg.Services.Carry.Owner(ctx, run.ID)
	if err != nil {
		return forgewrite.PR{}, err
	}
	t := forgewrite.Target{Repository: m.Repository, HeadBranch: repo.Branch, BaseBranch: m.Base, Member: owner, Run: run.ID, Login: m.Login}
	merged, err := s.cfg.Services.ForgeWrite.MergePR(ctx, t, m.PRNumber, m.MergeMethod, m.Head)
	if err != nil {
		return merged, err
	}
	s.recordCarryPR(ctx, run, repo, m.Repository, merged, false)
	return merged, nil
}

// carryRecorded is the run's recorded pull request in repo: number, or the
// newest one when number is 0.
func (s *Server) carryRecorded(ctx context.Context, method string, run, repo domain.Run, repository string, number int) (*store.RunPullRequest, error) {
	if s.cfg.Services.GitHub == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": GitHub reads are unavailable on this server"}
	}
	prs, err := s.cfg.Store.RunPullRequests(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	owner := carryRepoOwner(run, repo)
	i := slices.IndexFunc(prs, func(pr *store.RunPullRequest) bool {
		return pr.RepoWorkspace == owner && (number == 0 || pr.Number == number) && (repository == "" || strings.EqualFold(pr.Repository, repository))
	})
	if i < 0 {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: method + ": this session has no pull request yet; open it with cloudfield-internal pr create"}
	}
	return prs[i], nil
}

// carrySnapshot reads the run's pull request with the login of the owner of
// its session tree, stopping when the run is no longer confined.
func (s *Server) carrySnapshot(ctx context.Context, method string, run, repo domain.Run) (*store.RunPullRequest, githubservice.Account, githubservice.Snapshot, error) {
	pr, err := s.carryRecorded(ctx, method, run, repo, "", 0)
	if err != nil {
		return nil, githubservice.Account{}, githubservice.Snapshot{}, err
	}
	owner, err := s.cfg.Services.Carry.Owner(ctx, run.ID)
	if err != nil {
		return pr, githubservice.Account{}, githubservice.Snapshot{}, err
	}
	account, snap, err := s.cfg.Services.GitHub.MemberPullRequestSnapshot(ctx, owner, pr.Repository, pr.Number, func(ctx context.Context) error {
		confined, confinedErr := s.confined(ctx, run.ID)
		if confinedErr == nil && !confined {
			confinedErr = errors.New("the session is no longer carried")
		}
		return confinedErr
	})
	var reviewsErr *githubservice.ReviewsError
	if err != nil && !errors.As(err, &reviewsErr) {
		return pr, account, snap, err
	}
	draft := snap.Draft
	s.recordRunPR(ctx, run, &store.RunPullRequest{RunID: run.ID, RepoWorkspace: pr.RepoWorkspace, Repository: pr.Repository, Number: pr.Number,
		URL: cmp.Or(snap.URL, pr.URL), State: snap.State, Title: snap.Title, HeadBranch: snap.HeadRef, BaseBranch: snap.BaseRef, Draft: &draft,
		MergedAt: snap.MergedAt, ObservedAt: time.Now().UTC()}, false)
	return pr, account, snap, nil
}

func (s *Server) recordCarryPR(ctx context.Context, run, repo domain.Run, repository string, pr forgewrite.PR, opened bool) {
	draft := pr.Draft
	record := &store.RunPullRequest{RunID: run.ID, RepoWorkspace: carryRepoOwner(run, repo), Repository: repository, Number: pr.Number,
		URL: pr.URL, State: pr.State, Title: pr.Title, HeadBranch: pr.HeadBranch, BaseBranch: pr.BaseBranch, Draft: &draft, ObservedAt: time.Now().UTC()}
	if pr.State == "merged" {
		record.MergedAt = &record.ObservedAt
	}
	s.recordRunPR(ctx, run, record, opened)
}

func carryRepoOwner(run, repo domain.Run) domain.WorkspaceID {
	if repo.WorkspaceID == run.WorkspaceID {
		return ""
	}
	return repo.WorkspaceID
}

// carryForgeError is err as the session reads it. A login that cannot be
// used also raises a request to the person to connect GitHub for the
// repository and branch of repo, the run's view of the repository the call
// was for.
func (s *Server) carryForgeError(ctx context.Context, method string, repo domain.Run, err error) error {
	if !carryLoginFailed(err) {
		return carryMethodError(method, err)
	}
	owner, ownerErr := s.cfg.Services.Carry.Owner(ctx, repo.ID)
	if ownerErr != nil {
		return carryMethodError(method, fmt.Errorf("%w; reading who connects GitHub failed: %w", err, ownerErr))
	}
	name := string(owner)
	if member, memberErr := s.cfg.Store.GetMember(ctx, owner); memberErr == nil && member.DisplayName != "" {
		name = member.DisplayName
	}
	message := method + ": " + err.Error() + "; " + name + " has been asked to connect GitHub"
	if _, requestErr := s.cfg.Services.Carry.RequestLogin(ctx, repo, err); requestErr != nil {
		message = method + ": " + err.Error() + "; asking " + name + " to connect GitHub failed: " + requestErr.Error()
	}
	return &protocol.Error{Code: protocol.CodeDenied, Message: message}
}

// carryLoginFailed reports whether err is a GitHub login of the owner that
// is missing, cannot be used or was refused.
func carryLoginFailed(err error) bool {
	var login *forgewrite.LoginError
	return errors.As(err, &login) || errors.Is(err, githubservice.ErrNoLogin) || errors.Is(err, githubservice.ErrLoginUnusable) ||
		errors.Is(err, githubservice.ErrUnauthorized)
}

func carryMethodError(method string, err error) error {
	var perr *protocol.Error
	if errors.As(err, &perr) {
		return err
	}
	if errors.Is(err, forgewrite.ErrOtherHead) {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: method + ": " + err.Error() +
			"; the pull request exists at that head, not the one you pushed, so its head is not verified; push again, then check it with pr view"}
	}
	if errors.Is(err, forgewrite.ErrHeadNotPushed) {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: method + ": " + err.Error() + "; push first"}
	}
	var forge *forgewrite.Error
	if errors.As(err, &forge) {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": " + forge.Error()}
	}
	return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": " + err.Error()}
}

func (s *Server) carriedRunPRCreate(ctx context.Context, call runRepoCall, p protocol.RunPRCreateParams) (protocol.RunPRCreateResult, bool, error) {
	if confined, err := s.confined(ctx, call.run.ID); err != nil || !confined {
		return protocol.RunPRCreateResult{}, confined, err
	}
	result := protocol.RunPRCreateResult{Repo: p.Repo, AccountMemberID: string(call.account)}
	repo, target, err := s.carryTarget(ctx, call.run, p.Repo, p.Target.BaseBranch)
	if err == nil {
		var pr forgewrite.PR
		pr, err = s.carryCreate(ctx, protocol.MethodRunPRCreate, call.run, repo, target, p.Expected.Head, p.Title, p.Body, p.Draft)
		result.PullRequest, result.Created = carryPublicPR(target.Repository, pr), pr.Created
	}
	if err != nil {
		result.Created = false
		if !errors.Is(err, forgewrite.ErrOtherHead) {
			result.PullRequest = nil
		}
		result.Error = s.carryForgeError(ctx, protocol.MethodRunPRCreate, call.repo, err).Error()
	}
	return result, true, nil
}

func (s *Server) carriedRunPRRead(ctx context.Context, call runRepoCall, method, repoID string) (protocol.RunPRFeedbackResult, bool, error) {
	if confined, err := s.confined(ctx, call.run.ID); err != nil || !confined {
		return protocol.RunPRFeedbackResult{}, confined, err
	}
	result := protocol.RunPRFeedbackResult{Repo: repoID, AccountMemberID: string(call.account),
		Checks: []protocol.RunPRCheck{}, Comments: []protocol.RunPRComment{}, Reviews: []protocol.RunPRReview{}, ReviewComments: []protocol.RunPRReviewComment{}, CommentsUnavailable: true}
	pr, account, snap, err := s.carrySnapshot(ctx, method, call.run, call.repo)
	if err != nil {
		result.Error = s.carryForgeError(ctx, method, call.repo, err).Error()
		return result, true, nil
	}
	result.Identity = account.Login
	result.PullRequest = &protocol.RunPullRequest{Number: pr.Number, URL: cmp.Or(snap.URL, pr.URL), State: snap.State, Title: snap.Title, Draft: snap.Draft,
		Repository: pr.Repository, BaseBranch: snap.BaseRef, HeadRepository: pr.Repository, HeadBranch: snap.HeadRef, HeadOID: snap.HeadSHA, MergedAt: snap.MergedAt}
	result.Checks, result.Reviews, result.Truncated = snapshotFeedback(snap, protocol.MaxRunPRFeedbackEntries)
	return result, true, nil
}

// carriedRunPRMerge merges a carried run's pull request for the owner of
// its session tree, at the head commit the owner names.
func (s *Server) carriedRunPRMerge(ctx context.Context, member domain.MemberID, call runRepoCall, p protocol.RunPRMergeParams) (protocol.RunPRMergeResult, bool, error) {
	const method = protocol.MethodRunPRMerge
	if confined, err := s.confined(ctx, call.run.ID); err != nil || !confined {
		return protocol.RunPRMergeResult{}, confined, err
	}
	if err := carryPerson(ctx, method, member); err != nil {
		return protocol.RunPRMergeResult{}, true, err
	}
	if err := s.carryOwnerOnly(ctx, method, call.run.ID, member); err != nil {
		return protocol.RunPRMergeResult{}, true, err
	}
	if err := carryMergeMethod(method, p.Method); err != nil {
		return protocol.RunPRMergeResult{}, true, err
	}
	if !fullCommit(p.ExpectedHead) {
		return protocol.RunPRMergeResult{}, true, &protocol.Error{Code: protocol.CodeInvalidParams,
			Message: method + ": name the head commit you saw with expected_head; a carried session's pull request merges only at that head"}
	}
	result := protocol.RunPRMergeResult{Repo: p.Repo, AccountMemberID: string(call.account)}
	pr, err := s.carryLivePR(ctx, method, call.run, call.repo, p.Repository, p.Number)
	var shown carry.Request
	already := false
	if err == nil {
		shown, already, err = s.carryShown(ctx, call.run, call.repo, pr, p.Method)
	}
	if err == nil && already {
		s.carryMerged(ctx, call.run, pr, "")
		result.PullRequest = &protocol.RunPullRequest{Number: pr.Number, URL: pr.URL, State: "merged", Repository: pr.Repository, HeadRepository: pr.Repository}
		result.Merged = true
		return result, true, nil
	}
	if err == nil {
		shown.Head, shown.Base, shown.Login = p.ExpectedHead, cmp.Or(p.ExpectedBase, shown.Base), cmp.Or(p.ExpectedLogin, shown.Login)
		var merged forgewrite.PR
		merged, err = s.carryMerge(ctx, call.run, call.repo, shown)
		result.PullRequest, result.Merged = carryPublicPR(pr.Repository, merged), err == nil && merged.State == "merged"
	}
	if err != nil {
		result.PullRequest = nil
		result.Error = s.carryForgeError(ctx, method, call.repo, err).Error()
		return result, true, nil
	}
	s.carryMerged(ctx, call.run, pr, "")
	return result, true, nil
}

func fullCommit(sha string) bool {
	return len(sha) == 40 && strings.Trim(sha, "0123456789abcdef") == ""
}

// carriedPushTarget refuses a confined run's push to anywhere but its
// repository on the carried endpoint.
func (s *Server) carriedPushTarget(ctx context.Context, call runRepoCall, target protocol.RunGitPushTarget) error {
	confined, err := s.confined(ctx, call.run.ID)
	if err != nil || !confined {
		return err
	}
	if want := runrepo.CarryEndpoint(string(call.repo.WorkspaceID)); target.Repository != want {
		return &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodRunGitPush + ": a carried session pushes only to " + want}
	}
	return nil
}

func carryPublicPR(repository string, pr forgewrite.PR) *protocol.RunPullRequest {
	if pr.Number == 0 {
		return nil
	}
	return &protocol.RunPullRequest{Number: pr.Number, URL: pr.URL, State: pr.State, Title: pr.Title, Draft: pr.Draft, Repository: repository,
		BaseBranch: pr.BaseBranch, HeadRepository: repository, HeadBranch: pr.HeadBranch, HeadOID: pr.HeadOID}
}
