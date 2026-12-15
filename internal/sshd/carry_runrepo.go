package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/carry"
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
	// Forwarded is the head last forwarded to GitHub for branch, empty when
	// none was.
	Forwarded(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, branch string) (string, error)
	// Lifted reports whether the run's tree may merge without asking.
	Lifted(ctx context.Context, run domain.RunID) (bool, error)
	// RequestMerge and RequestLogin raise a request to the run's person and
	// return its id.
	RequestMerge(ctx context.Context, run domain.Run, ws domain.WorkspaceID, m carry.Request) (string, error)
	RequestLogin(ctx context.Context, run domain.Run, cause error) (string, error)
	// Owner is the member who owns the run's session tree and answers its
	// requests.
	Owner(ctx context.Context, run domain.RunID) (domain.MemberID, error)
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
		pr, err := s.carryCreate(ctx, method, run, repo, target, p.Title, p.Body, p.Draft)
		if err != nil {
			return nil, s.carryForgeError(ctx, method, run, err)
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
			return nil, carryMethodError(method, err)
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
		repo, err := repoView(&run, p.Repo)
		if err != nil {
			return nil, err
		}
		pr, err := s.carryRecorded(ctx, method, run, repo, "", 0)
		if err != nil {
			return nil, err
		}
		result := protocol.CarryPRResult{Repo: p.Repo, Repository: pr.Repository, Number: pr.Number, URL: pr.URL, State: pr.State}
		lifted, err := s.cfg.Services.Carry.Lifted(ctx, run.ID)
		if err != nil {
			return nil, carryMethodError(method, err)
		}
		shown, err := s.carryShown(ctx, run, repo, pr, p.Method)
		if err != nil {
			return nil, carryMethodError(method, err)
		}
		if !lifted {
			result.Requested, err = s.cfg.Services.Carry.RequestMerge(ctx, run, repo.WorkspaceID, shown)
			if err != nil {
				return nil, carryMethodError(method, err)
			}
			return result, nil
		}
		merged, err := s.carryMerge(ctx, protocol.MethodCarryPRMerge, run, repo, shown)
		if err != nil {
			return nil, s.carryForgeError(ctx, method, run, err)
		}
		result.State, result.HeadOID = merged.State, merged.HeadOID
		return result, nil
	}
	return nil, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + method}
}

// MergeCarriedPR merges, on the server, the pull request merge request r
// names, for the person who allowed it, and returns the line the session is
// told. It merges only while the repository, number, head, base, login and
// method r stored still hold; otherwise its error matches
// forgewrite.ErrShownChanged.
func (s *Server) MergeCarriedPR(ctx context.Context, r carry.Request) (string, error) {
	if err := carryPersonOnly(ctx, protocol.MethodCarryPRMerge); err != nil {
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
	pr, err := s.carryRecorded(ctx, protocol.MethodCarryPRMerge, *run, repo, r.Repository, r.PRNumber)
	if err != nil {
		return "", err
	}
	now, err := s.carryShown(ctx, *run, repo, pr, r.MergeMethod)
	if err != nil {
		return "", err
	}
	if now.Repository != r.Repository || now.PRNumber != r.PRNumber || now.Head != r.Head || now.Base != r.Base || !strings.EqualFold(now.Login, r.Login) {
		return "", s.carryShownAgain(ctx, *run, repo, now, fmt.Sprintf("#%d is now %s into %s by %s", now.PRNumber, now.Head, now.Base, now.Login))
	}
	merged, err := s.carryMerge(ctx, protocol.MethodCarryPRMerge, *run, repo, r)
	if errors.Is(err, forgewrite.ErrShownChanged) {
		now, readErr := s.carryShown(ctx, *run, repo, pr, r.MergeMethod)
		if readErr != nil {
			return "", fmt.Errorf("%s; reading #%d again failed: %v", err.Error(), r.PRNumber, readErr)
		}
		return "", s.carryShownAgain(ctx, *run, repo, now, err.Error())
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("merged #%d into %s", merged.Number, merged.BaseBranch), nil
}

// carryShownAgain raises a merge request for what the pull request shows
// now, in place of the one whose tap found it changed. Only once the new
// request is raised does the error match forgewrite.ErrShownChanged, which
// withdraws the old one; otherwise it is a plain error.
func (s *Server) carryShownAgain(ctx context.Context, run, repo domain.Run, now carry.Request, changed string) error {
	id, err := s.cfg.Services.Carry.RequestMerge(ctx, run, repo.WorkspaceID, now)
	if err != nil {
		return fmt.Errorf("%s; asking again failed: %v", changed, err)
	}
	return fmt.Errorf("%w: %s; request %s asks again", forgewrite.ErrShownChanged, changed, id)
}

// carryPersonOnly refuses a merge on a carried run's behalf to a connector
// and to the Assistant.
func carryPersonOnly(ctx context.Context, method string) error {
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	if fromAssistant(ctx) || id.connector != "" {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": a person merges a carried session's pull request in Cloudfield, not a connector or the Assistant"}
	}
	return nil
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

// carryTarget is the GitHub repository and branches a confined run's forge
// write acts on, from the workspace origin and the run's own branch.
func (s *Server) carryTarget(ctx context.Context, run domain.Run, repoID, base string) (domain.Run, forgewrite.Target, error) {
	repo, err := repoView(&run, repoID)
	if err != nil {
		return repo, forgewrite.Target{}, err
	}
	workspace, err := s.cfg.Store.GetWorkspace(ctx, repo.WorkspaceID)
	if err != nil {
		return repo, forgewrite.Target{}, err
	}
	repository := strings.ToLower(protocol.GitHubRemoteRepository(workspace.Origin))
	if repository == "" {
		return repo, forgewrite.Target{}, errors.New("this repository has no GitHub origin, so a person publishes its branch")
	}
	return repo, forgewrite.Target{Repository: repository, HeadBranch: repo.Branch, BaseBranch: cmp.Or(base, repo.BaseBranch, workspace.BaseBranch),
		Member: run.HomeMember(), Run: run.ID}, nil
}

func (s *Server) carryCreate(ctx context.Context, method string, run, repo domain.Run, t forgewrite.Target, title, body string, draft bool) (forgewrite.PR, error) {
	if title == "" || len(title) > 512 || !utf8.ValidString(title) || strings.ContainsFunc(title, unicode.IsControl) ||
		len(body) > protocol.MaxRunPRBodyBytes || strings.ContainsRune(body, 0) {
		return forgewrite.PR{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: method + ": the title must be one line of at most 512 bytes and the body at most 32 KiB"}
	}
	head, err := s.cfg.Services.Carry.Forwarded(ctx, run.ID, repo.WorkspaceID, t.HeadBranch)
	if err != nil {
		return forgewrite.PR{}, err
	}
	if head == "" {
		return forgewrite.PR{}, &protocol.Error{Code: protocol.CodeInvalidState, Message: method + ": push first: git push origin HEAD:" + t.HeadBranch}
	}
	pr, err := s.cfg.Services.ForgeWrite.CreatePR(ctx, t, title, body, draft)
	if err != nil {
		return pr, err
	}
	s.recordCarryPR(ctx, run, repo, t.Repository, pr, pr.Created)
	return pr, nil
}

// carryShown is the merge request for pr as it stands now: its head and base
// as GitHub reports them to the run's home login, that login, and method.
func (s *Server) carryShown(ctx context.Context, run, repo domain.Run, pr *store.RunPullRequest, method string) (carry.Request, error) {
	account, snap, err := s.cfg.Services.GitHub.MemberPullRequestSnapshot(ctx, run.HomeMember(), pr.Repository, pr.Number, func(context.Context) error { return nil })
	var reviewsErr *githubservice.ReviewsError
	if err != nil && !errors.As(err, &reviewsErr) {
		return carry.Request{}, err
	}
	return carry.Request{RunID: run.ID, WorkspaceID: repo.WorkspaceID, Kind: carry.RequestMerge, Repository: pr.Repository, PRNumber: pr.Number,
		Head: snap.HeadSHA, Base: snap.BaseRef, Login: account.Login, MergeMethod: cmp.Or(method, "squash")}, nil
}

// carryMerge merges what m names, with the forge checking its head, base and
// login again at the write. Only a person reaches the write.
func (s *Server) carryMerge(ctx context.Context, method string, run, repo domain.Run, m carry.Request) (forgewrite.PR, error) {
	if err := carryPersonOnly(ctx, method); err != nil {
		return forgewrite.PR{}, err
	}
	t := forgewrite.Target{Repository: m.Repository, HeadBranch: repo.Branch, BaseBranch: m.Base, Member: run.HomeMember(), Run: run.ID, Login: m.Login}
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

// carrySnapshot reads the run's pull request with its home member's login,
// stopping when the run is no longer confined.
func (s *Server) carrySnapshot(ctx context.Context, method string, run, repo domain.Run) (*store.RunPullRequest, githubservice.Account, githubservice.Snapshot, error) {
	pr, err := s.carryRecorded(ctx, method, run, repo, "", 0)
	if err != nil {
		return nil, githubservice.Account{}, githubservice.Snapshot{}, err
	}
	account, snap, err := s.cfg.Services.GitHub.MemberPullRequestSnapshot(ctx, run.HomeMember(), pr.Repository, pr.Number, func(ctx context.Context) error {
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
// used also raises a request to the person to connect GitHub.
func (s *Server) carryForgeError(ctx context.Context, method string, run domain.Run, err error) error {
	var login *forgewrite.LoginError
	if !errors.As(err, &login) {
		return carryMethodError(method, err)
	}
	name := string(run.HomeMember())
	if member, memberErr := s.cfg.Store.GetMember(ctx, run.HomeMember()); memberErr == nil && member.DisplayName != "" {
		name = member.DisplayName
	}
	message := method + ": " + login.Error() + "; " + name + " has been asked to connect GitHub"
	if _, requestErr := s.cfg.Services.Carry.RequestLogin(ctx, run, login.Err); requestErr != nil {
		message = method + ": " + login.Error() + "; asking " + name + " to connect GitHub failed: " + requestErr.Error()
	}
	return &protocol.Error{Code: protocol.CodeDenied, Message: message}
}

func carryMethodError(method string, err error) error {
	var perr *protocol.Error
	if errors.As(err, &perr) {
		return err
	}
	var forge *forgewrite.Error
	if errors.As(err, &forge) {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": " + forge.Error()}
	}
	return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": " + err.Error()}
}

// The member methods below answer for a confined run on the server; each
// returns handled false for a run that is not confined.

func (s *Server) carriedRunPRCreate(ctx context.Context, call runRepoCall, p protocol.RunPRCreateParams) (protocol.RunPRCreateResult, bool, error) {
	if confined, err := s.confined(ctx, call.run.ID); err != nil || !confined {
		return protocol.RunPRCreateResult{}, confined, err
	}
	result := protocol.RunPRCreateResult{Repo: p.Repo, AccountMemberID: string(call.account)}
	repo, target, err := s.carryTarget(ctx, call.run, p.Repo, p.Target.BaseBranch)
	if err == nil {
		var pr forgewrite.PR
		pr, err = s.carryCreate(ctx, protocol.MethodRunPRCreate, call.run, repo, target, p.Title, p.Body, p.Draft)
		result.PullRequest, result.Created = carryPublicPR(target.Repository, pr), pr.Created
	}
	if err != nil {
		result.PullRequest = nil
		result.Error = s.carryForgeError(ctx, protocol.MethodRunPRCreate, call.run, err).Error()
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
		result.Error = carryMethodError(method, err).Error()
		return result, true, nil
	}
	result.Identity = account.Login
	result.PullRequest = &protocol.RunPullRequest{Number: pr.Number, URL: cmp.Or(snap.URL, pr.URL), State: snap.State, Title: snap.Title, Draft: snap.Draft,
		Repository: pr.Repository, BaseBranch: snap.BaseRef, HeadRepository: pr.Repository, HeadBranch: snap.HeadRef, HeadOID: snap.HeadSHA, MergedAt: snap.MergedAt}
	result.Checks, result.Reviews, result.Truncated = snapshotFeedback(snap, protocol.MaxRunPRFeedbackEntries)
	return result, true, nil
}

func (s *Server) carriedRunPRMerge(ctx context.Context, member domain.MemberID, call runRepoCall, p protocol.RunPRMergeParams) (protocol.RunPRMergeResult, bool, error) {
	if confined, err := s.confined(ctx, call.run.ID); err != nil || !confined {
		return protocol.RunPRMergeResult{}, confined, err
	}
	if err := carryPersonOnly(ctx, protocol.MethodRunPRMerge); err != nil {
		return protocol.RunPRMergeResult{}, true, err
	}
	if err := s.carryOwnerOnly(ctx, protocol.MethodRunPRMerge, call.run.ID, member); err != nil {
		return protocol.RunPRMergeResult{}, true, err
	}
	result := protocol.RunPRMergeResult{Repo: p.Repo, AccountMemberID: string(call.account)}
	pr, err := s.carryRecorded(ctx, protocol.MethodRunPRMerge, call.run, call.repo, p.Repository, p.Number)
	var shown carry.Request
	if err == nil {
		shown, err = s.carryShown(ctx, call.run, call.repo, pr, p.Method)
	}
	if err == nil {
		shown.Head, shown.Base, shown.Login = cmp.Or(p.ExpectedHead, shown.Head), cmp.Or(p.ExpectedBase, shown.Base), cmp.Or(p.ExpectedLogin, shown.Login)
		var merged forgewrite.PR
		merged, err = s.carryMerge(ctx, protocol.MethodRunPRMerge, call.run, call.repo, shown)
		result.PullRequest, result.Merged = carryPublicPR(pr.Repository, merged), err == nil && merged.State == "merged"
	}
	if err != nil {
		result.PullRequest = nil
		result.Error = s.carryForgeError(ctx, protocol.MethodRunPRMerge, call.run, err).Error()
	}
	return result, true, nil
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
