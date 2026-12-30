package sshd

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/fallback"
	githubservice "github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runrepo"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// RunRepoService resolves only a stored live run. The transport supplies human
// authority, never a caller-selected container/account/workdir. This seam is
// deliberately absent from the run-agent development dispatcher.
type RunRepoService interface {
	Native() *runrepo.Service
	Execution(context.Context, domain.Run) (runrepo.Execution, error)
}

func init() {
	registerGuarded(protocol.MethodRunGitStatus, permissions.View, runTarget, (*Server).runGitStatus)
	registerGuarded(protocol.MethodRunGitDiff, permissions.View, runTarget, (*Server).runGitDiff)
	registerGuarded(protocol.MethodRunGitCommit, permissions.Push, runTarget, (*Server).runGitCommit)
	registerGuarded(protocol.MethodRunGitPush, permissions.Push, runTarget, (*Server).runGitPush)
	registerGuarded(protocol.MethodRunGitLog, permissions.View, runTarget, (*Server).runGitLog)
	registerGuarded(protocol.MethodRunPRStatus, permissions.View, runTarget, prReads((*Server).runPRStatus))
	registerGuarded(protocol.MethodRunPRCreate, permissions.Push, runTarget, prReads((*Server).runPRCreate))
	registerGuarded(protocol.MethodRunPRFeedback, permissions.View, runTarget, prReads((*Server).runPRFeedback))
	registerGuarded(protocol.MethodRunPRMerge, permissions.Push, runTarget, prReads((*Server).runPRMerge))
}

func decodeRunRepo(raw json.RawMessage, dst any) *protocol.Error {
	if len(raw) == 0 || len(raw) > protocol.MaxRunRepoParamsBytes || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return invalidParams("repository params must be a bounded JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return invalidParams("invalid repository params: " + err.Error())
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return invalidParams("repository params must contain one JSON object")
	}
	return nil
}

type runRepoCall struct {
	run         domain.Run
	repo        domain.Run
	native      *runrepo.Service
	execution   runrepo.Execution
	account     domain.MemberID
	home        domain.MemberID
	accountName string
	// authorize rechecks the caller's access to the run and its account;
	// it is set even when the run has no live execution.
	authorize func(context.Context, bool) error
}

// repoOwner is the workspace of the extra repository the call acts on, empty
// for the run's own.
func (c runRepoCall) repoOwner() domain.WorkspaceID {
	if c.repo.WorkspaceID == c.run.WorkspaceID {
		return ""
	}
	return c.repo.WorkspaceID
}

// runRepoAuthority is member's call on runID's repository repoID. With
// checkout, the call reads or writes the session's checkout itself, which
// an agent that does not read what the session writes is refused with the
// line, at every check.
func (s *Server) runRepoAuthority(ctx context.Context, member domain.MemberID, runID, repoID string, mutation, checkout bool) (runRepoCall, error) {
	var call runRepoCall
	if runID == "" {
		return call, invalidParams("run_id is required")
	}
	if s.cfg.Services.RunRepo == nil || s.cfg.Services.RunRepo.Native() == nil {
		return call, &protocol.Error{Code: protocol.CodeUnavailable, Message: "session repository service unavailable"}
	}
	run, runErr := s.cfg.Store.GetRun(ctx, domain.RunID(runID))
	if runErr != nil {
		return call, runErr
	}
	repo, repoErr := repoView(run, repoID)
	if repoErr != nil {
		return call, repoErr
	}
	account := run.AccountMember()
	authorize := s.runRepoAuthorize(member, run, repo, repoID)
	if checkout {
		repoAuthorize := authorize
		authorize = func(ctx context.Context, mutate bool) error {
			if err := repoAuthorize(ctx, mutate); err != nil {
				return err
			}
			if refusal := s.transcriptRefusal(ctx, member, run.ID); refusal != nil {
				return refusal
			}
			return nil
		}
	}
	if authorityErr := authorize(ctx, mutation); authorityErr != nil {
		return call, authorityErr
	}
	if mutation {
		s.cfg.Runs.NoteUse(run.ID)
	}
	execution, executionErr := s.cfg.Services.RunRepo.Execution(ctx, *run)
	if executionErr != nil {
		call.run, call.repo, call.account, call.home, call.authorize = *run, repo, account, run.HomeMember(), authorize
		return call, executionErr
	}
	if repo.WorkspaceID != run.WorkspaceID {
		extra, _ := run.ExtraRepo(repo.WorkspaceID)
		execution.WorkDir = extra.Path
	}
	liveAuthorize := execution.Authorize
	if liveAuthorize == nil {
		return call, errors.New("session repository execution has no live authorization fence")
	}
	execution.Authorize = func(ctx context.Context, mutate bool) error {
		if liveAuthorityErr := authorize(ctx, mutate); liveAuthorityErr != nil {
			return liveAuthorityErr
		}
		return liveAuthorize(ctx, mutate)
	}
	owner, ownerErr := s.cfg.Store.GetMember(ctx, account)
	if ownerErr != nil {
		return call, ownerErr
	}
	return runRepoCall{run: *run, repo: repo, native: s.cfg.Services.RunRepo.Native(), execution: execution, account: account, accountName: owner.DisplayName}, nil
}

// runRepoAuthorize checks member's access to run and its repository repo,
// named repoID, the session account still the one run has now, and the
// ownership of its harness login; with mutate, Push and Steer too.
func (s *Server) runRepoAuthorize(member domain.MemberID, run *domain.Run, repo domain.Run, repoID string) func(context.Context, bool) error {
	account := run.AccountMember()
	return func(ctx context.Context, mutate bool) error {
		return s.lockAuthorization(func() error {
			if memberErr := s.checkMember(ctx, member); memberErr != nil {
				return memberErr
			}
			actor, actorErr := resolveActor(ctx, s.cfg.Store, member)
			if actorErr != nil {
				return actorErr
			}
			target, targetErr := resolveRunTarget(ctx, s.cfg.Store, run.ID)
			if targetErr != nil {
				return targetErr
			}
			capability := permissions.View
			if mutate {
				capability = permissions.Push
			}
			if capabilityErr := permissions.Check(capability, actor, target); capabilityErr != nil {
				return capabilityErr
			}
			if repo.WorkspaceID != run.WorkspaceID {
				if !actor.Reaches(repo.WorkspaceID) {
					return invalidParams("repo " + repoID + " is not one of the session's repos")
				}
				if repoErr := permissions.Check(capability, actor, permissions.Target{Workspace: repo.WorkspaceID}); repoErr != nil {
					return repoErr
				}
			}
			// Editing a protected/other member's checkout is also steering it.
			if mutate {
				if steeringErr := permissions.Check(permissions.Steer, actor, target); steeringErr != nil {
					return steeringErr
				}
			}
			current, currentErr := s.cfg.Store.GetRun(ctx, run.ID)
			if currentErr != nil {
				return currentErr
			}
			if current.AccountMember() != account {
				return fmt.Errorf("%w: session account changed; refresh before acting", permissions.ErrDenied)
			}
			return fallback.ResolveRunLogin(ctx, s.cfg.Store, member, current, nil)
		})
	}
}

func repoView(run *domain.Run, repoID string) (domain.Run, error) {
	if repoID == "" || domain.WorkspaceID(repoID) == run.WorkspaceID {
		return *run, nil
	}
	extra, ok := run.ExtraRepo(domain.WorkspaceID(repoID))
	if !ok {
		return domain.Run{}, invalidParams("repo " + repoID + " is not one of the session's repos")
	}
	view := *run
	view.WorkspaceID, view.Branch, view.Worktree = extra.WorkspaceID, extra.Branch, extra.Worktree
	view.BaseBranch, view.BaseCommit = extra.BaseBranch, extra.BaseCommit
	view.WorkingBranch, view.StartPR = extra.WorkingBranch, nil
	return view, nil
}

func repoError(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func repoActual(err error) *protocol.RunGitExpected {
	var stale *runrepo.StaleError
	if errors.As(err, &stale) {
		return &stale.Actual
	}
	return nil
}

func publicPR(pr *runrepo.PullRequest) *protocol.RunPullRequest {
	if pr == nil {
		return nil
	}
	return &protocol.RunPullRequest{Number: pr.Number, URL: pr.URL, State: pr.State, Title: pr.Title, Draft: pr.Draft, Repository: pr.Target.Repository, BaseBranch: pr.Target.BaseBranch, HeadRepository: pr.Target.HeadRepository, HeadBranch: pr.Target.HeadBranch, HeadOID: pr.Head, MergedAt: pr.MergedAt}
}

func (s *Server) runGitStatus(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	var p protocol.RunGitStatusParams
	if err := decodeRunRepo(raw, &p); err != nil {
		return nil, err
	}
	call, err := s.runRepoAuthority(ctx, member, p.RunID, p.Repo, false, true)
	// A session with no sandbox has no working tree to read: its recorded
	// branch and published head answer, with why nothing more is known.
	if errors.Is(err, scheduler.ErrNoLiveEnvironment) && s.noSandbox(call.run.ID) {
		result := protocol.RunGitStatusResult{Repo: p.Repo, Branch: cmp.Or(call.repo.WorkingBranch, call.repo.Branch), AccountMemberID: string(call.account),
			Changes: []protocol.RunGitChange{}, Remotes: []protocol.RunGitRemote{}, Error: repoError(err)}
		if call.repoOwner() == "" {
			result.Head = call.run.LastCommit
		}
		return result, nil
	}
	if err != nil {
		return nil, rpcError(err)
	}
	call.execution.NoOptionalLocks = fromAssistant(ctx)
	state, err := call.native.Status(ctx, call.execution)
	result := protocol.RunGitStatusResult{Repo: p.Repo, Branch: state.Branch, Head: state.Head, Detached: state.Detached, Unborn: state.Unborn, Changes: state.Changes, AccountMemberID: string(call.account), AccountName: call.accountName, Remotes: []protocol.RunGitRemote{}}
	if err == nil && !state.Unborn {
		result.HeadSubject, err = call.native.Subject(ctx, call.execution, state.Head)
	}
	if err == nil {
		result.Remotes, result.Upstream, err = call.native.Remotes(ctx, call.execution, state.Branch)
	}
	// The assistant gets no command output, which the screen does not judge.
	if err != nil && fromAssistant(ctx) {
		var failed *runrepo.CommandError
		switch {
		case errors.Is(err, runrepo.ErrTruncated):
			return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: protocol.MethodRunGitStatus + ": " + runrepo.ErrTruncated.Error()}
		case errors.As(err, &failed):
			return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: fmt.Sprintf("%s: %s exited %d", protocol.MethodRunGitStatus, failed.Operation, failed.Output.ExitCode)}
		}
		return nil, rpcError(err)
	}
	if err != nil {
		result.Output = runrepo.FailureOutput(result.Output, err)
		result.Truncated = errors.Is(err, runrepo.ErrTruncated) || result.Output.Truncated
		result.Error = repoError(err)
		return result, nil
	}
	// The assistant's status reads the checkout only: the GitHub login
	// lookup goes over the network, and the assistant receives no identity.
	if fromAssistant(ctx) {
		return result, nil
	}
	result.Identity, err = call.native.Identity(ctx, call.execution)
	if err != nil {
		// A missing GitHub login does not hide otherwise useful local Git
		// state. Permission/lifecycle revocation still fails the operation.
		var commandErr *runrepo.CommandError
		if errors.As(err, &commandErr) {
			result.IdentityError = repoError(err)
		} else {
			result.Error = repoError(err)
		}
		result.Output = runrepo.FailureOutput(result.Output, err)
	}
	return result, nil
}

func (s *Server) runGitDiff(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	var p protocol.RunGitDiffParams
	if err := decodeRunRepo(raw, &p); err != nil {
		return nil, err
	}
	call, err := s.runRepoAuthority(ctx, member, p.RunID, p.Repo, false, true)
	if err != nil {
		return nil, rpcError(err)
	}
	diff, err := call.native.Diff(ctx, call.execution, runrepo.DiffRequest{Paths: p.Paths, Staged: p.Staged, Base: p.Base, BaseBranch: call.repo.BaseBranch, ForkPoint: call.repo.BaseCommit})
	return protocol.RunGitDiffResult{Repo: p.Repo, BaseRef: diff.BaseRef, State: diff.State, Output: runrepo.FailureOutput(diff.Output, err), Error: repoError(err)}, nil
}

func (s *Server) runGitCommit(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	var p protocol.RunGitCommitParams
	if err := decodeRunRepo(raw, &p); err != nil {
		return nil, err
	}
	call, err := s.runRepoAuthority(ctx, member, p.RunID, p.Repo, true, true)
	if err != nil {
		return nil, rpcError(err)
	}
	commit, err := call.native.Commit(ctx, call.execution, runrepo.CommitRequest{Expected: p.Expected, Paths: p.Paths, Message: p.Message})
	return protocol.RunGitCommitResult{Repo: p.Repo, Committed: commit.Committed, Head: commit.Head, IndexUpdated: commit.IndexUpdated, HooksRun: false, Output: runrepo.FailureOutput(commit.Output, err), Error: repoError(err), Actual: repoActual(err)}, nil
}

func (s *Server) runGitPush(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	var p protocol.RunGitPushParams
	if err := decodeRunRepo(raw, &p); err != nil {
		return nil, err
	}
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	if id.connector != "" && (p.Target != (protocol.RunGitPushTarget{}) || p.Expected.Branch == "" || p.Expected.Head == "" || !domain.ValidMirrorSHA(p.Expected.Head)) {
		return nil, invalidParams("run.git.push: a connector must supply the reviewed branch and full head, with no target")
	}
	call, err := s.runRepoAuthority(ctx, member, p.RunID, p.Repo, true, true)
	if err != nil {
		return nil, rpcError(err)
	}
	if err = s.carriedPushTarget(ctx, call, p.Target); err != nil {
		if id.connector != "" && rpcError(err).Code == protocol.CodeDenied {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "run.git.push: a connector cannot push a carried session"}
		}
		return nil, rpcError(err)
	}
	if id.connector != "" {
		call.execution.ConnectorPublish = true
		if perr := s.connectorPushTarget(ctx, call, &p); perr != nil {
			return nil, perr
		}
	}
	// The pushed branch keeps the name it is pushed under, as a pull's does.
	if call.repoOwner() == "" {
		if err = s.cfg.Runs.FinalizeBranch(ctx, call.run.ID); err != nil {
			return nil, rpcError(err)
		}
	}
	push, err := call.native.Push(ctx, call.execution, runrepo.PushRequest{Expected: p.Expected, Target: runrepo.PushTarget(p.Target)})
	if id.connector != "" {
		if err != nil {
			return nil, connectorPushError(err)
		}
		return protocol.RunGitPushResult{Repo: p.Repo, Pushed: push.Pushed, Head: push.Head}, nil
	}
	return protocol.RunGitPushResult{Repo: p.Repo, Pushed: push.Pushed, Head: push.Head, Target: protocol.RunGitPushTarget(push.Target), Output: runrepo.FailureOutput(push.Output, err), Error: repoError(err), Actual: repoActual(err)}, nil
}

// The connector pushes the session branch to its workspace's origin only.
// The checkout's upstream must agree so a subsequent PR uses the same head.
func (s *Server) connectorPushTarget(ctx context.Context, call runRepoCall, p *protocol.RunGitPushParams) *protocol.Error {
	ws, err := s.cfg.Store.GetWorkspace(ctx, call.repo.WorkspaceID)
	if err != nil {
		return rpcError(err)
	}
	branch := p.Expected.Branch
	switch {
	case !call.run.Status.Live():
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: "run.git.push: resume the session before publishing"}
	case branch != cmp.Or(call.repo.WorkingBranch, call.repo.Branch):
		return &protocol.Error{Code: protocol.CodeConflict, Message: "run.git.push: the reviewed branch must be the session branch"}
	case branch == cmp.Or(ws.BaseBranch, domain.DefaultBaseBranch) || branch == call.repo.BaseBranch:
		return &protocol.Error{Code: protocol.CodeDenied, Message: "run.git.push: a connector cannot push to a base branch"}
	case branch == call.repo.Branch && p.Expected.Head == call.repo.BaseCommit:
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: "run.git.push: no commit beyond the base. Ask the session to commit its changes first."}
	case ws.Origin == "":
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: "run.git.push: the workspace has no origin"}
	}
	if pr := call.repo.StartPR; pr != nil && (branch != pr.HeadBranch || !protocol.SameRepository(protocol.GitHubRemoteRepository(ws.Origin), pr.HeadRepository)) {
		return &protocol.Error{Code: protocol.CodeConflict, Message: "run.git.push: the branch and origin must match the starting pull request's head"}
	}
	if err = call.native.CheckExpected(ctx, call.execution, p.Expected); err != nil {
		return connectorPushError(err)
	}
	remotes, upstream, err := call.native.Remotes(ctx, call.execution, branch)
	if err != nil {
		return connectorPushError(err)
	}
	p.Target = protocol.DefaultPushTarget(remotes, upstream, branch, true)
	if p.Target.Remote != "origin" || p.Target.Repository != ws.Origin || p.Target.HeadBranch != branch {
		return &protocol.Error{Code: protocol.CodeConflict, Message: "run.git.push: the checkout must push to the same branch at the workspace origin with exactly one push URL"}
	}
	defaultBranch, _, _, err := call.native.PushBase(ctx, call.execution, runrepo.PushTarget(p.Target), p.Expected.Head)
	if err != nil {
		return connectorPushError(err)
	}
	if branch == defaultBranch {
		return &protocol.Error{Code: protocol.CodeDenied, Message: "run.git.push: a connector cannot push to the remote default branch"}
	}
	return nil
}

// Git errors can contain remote URLs and command output.
func connectorPushError(err error) *protocol.Error {
	var failed *runrepo.CommandError
	switch {
	case errors.Is(err, runrepo.ErrStale):
		return &protocol.Error{Code: protocol.CodeConflict, Message: "run.git.push: the branch or head changed. Review cloudfield_session_changes again."}
	case errors.As(err, &failed):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: fmt.Sprintf("run.git.push: %s exited %d. Check the remote branch before retrying.", failed.Operation, failed.Output.ExitCode)}
	case errors.Is(err, permissions.ErrDenied), errors.Is(err, permissions.ErrNoAccess):
		return rpcError(err)
	default:
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: "run.git.push: could not verify the branch at origin. Check the session's remote and fetch before retrying."}
	}
}

func (s *Server) runPRStatus(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	var p protocol.RunPRStatusParams
	if err := decodeRunRepo(raw, &p); err != nil {
		return nil, err
	}
	call, err := s.runRepoAuthority(ctx, member, p.RunID, p.Repo, false, false)
	if errors.Is(err, scheduler.ErrNoLiveEnvironment) {
		run, runErr := s.cfg.Store.GetRun(ctx, domain.RunID(p.RunID))
		if runErr != nil {
			return nil, rpcError(runErr)
		}
		if run.Status.Terminal() || s.noSandbox(run.ID) {
			result, perr := s.recordedPRStatus(ctx, call, p, err)
			if perr != nil {
				return nil, perr
			}
			return result, nil
		}
	}
	if err != nil {
		return nil, rpcError(err)
	}
	switch read, carried, carryErr := s.carriedRunPRRead(ctx, call, protocol.MethodRunPRStatus, p.Repo); {
	case carryErr != nil:
		return nil, rpcError(carryErr)
	case carried:
		return protocol.RunPRStatusResult{Repo: read.Repo, Identity: read.Identity, AccountMemberID: read.AccountMemberID, PullRequest: read.PullRequest, Error: read.Error}, nil
	}
	var status runrepo.PRResult
	perr, err := s.prDefaults(ctx, call, &p.Expected, &p.Target)
	if perr != nil {
		return nil, perr
	}
	if err == nil {
		err = call.native.CheckExpected(ctx, call.execution, p.Expected)
	}
	if err == nil {
		status, err = call.native.LookupPR(ctx, call.execution, runrepo.PRTarget(p.Target))
	}
	if status.PullRequest != nil {
		s.recordPR(ctx, call, status.PullRequest, false)
	}
	result := protocol.RunPRStatusResult{Repo: p.Repo, Identity: status.Identity, AccountMemberID: string(call.account), PullRequest: publicPR(status.PullRequest), Output: runrepo.FailureOutput(status.Output, err), Error: repoError(err), Actual: repoActual(err)}
	if err == nil {
		result.Expected, result.Target = &p.Expected, &p.Target
	}
	return result, nil
}

func (s *Server) runPRCreate(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	var p protocol.RunPRCreateParams
	if err := decodeRunRepo(raw, &p); err != nil {
		return nil, err
	}
	call, err := s.runRepoAuthority(ctx, member, p.RunID, p.Repo, true, false)
	if err != nil {
		return nil, rpcError(err)
	}
	switch result, carried, carryErr := s.carriedRunPRCreate(ctx, call, p); {
	case carryErr != nil:
		return nil, rpcError(carryErr)
	case carried:
		return result, nil
	}
	created, err := call.native.CreatePR(ctx, call.execution, runrepo.PRCreateRequest{Expected: p.Expected, Target: runrepo.PRTarget(p.Target), Title: p.Title, Body: p.Body, Draft: p.Draft, ExpectedLogin: p.ExpectedLogin})
	if created.PullRequest != nil {
		s.recordPR(ctx, call, created.PullRequest, created.Created || created.Reconciled)
	}
	return protocol.RunPRCreateResult{Repo: p.Repo, Identity: created.Identity, AccountMemberID: string(call.account), PullRequest: publicPR(created.PullRequest), Created: created.Created, Reconciled: created.Reconciled, CreationUncertain: created.CreationUncertain, Output: runrepo.FailureOutput(created.Output, err), Error: repoError(err), Actual: repoActual(err)}, nil
}

// recordPR keeps the PR a run opened, or the state of one it opened before,
// for insights, and publishes run.pr when that is new or changed state. It
// outlives a cancelled request, since CreatePR can confirm a PR after one. A
// failure is only logged: the GitHub side already happened and must not be
// reported as failed.
func (s *Server) recordPR(ctx context.Context, call runRepoCall, pr *runrepo.PullRequest, opened bool) {
	s.recordRunPR(ctx, call.run, &store.RunPullRequest{
		RunID: call.run.ID, RepoWorkspace: call.repoOwner(), Repository: strings.ToLower(pr.Target.Repository), Number: pr.Number,
		URL: pr.URL, State: pr.State, Title: pr.Title, HeadSHA: pr.Head, HeadBranch: pr.Target.HeadBranch, BaseBranch: pr.Target.BaseBranch, Draft: &pr.Draft,
		MergedAt: pr.MergedAt, ObservedAt: time.Now().UTC(),
	}, opened)
}

func (s *Server) recordRunPR(ctx context.Context, run domain.Run, pr *store.RunPullRequest, opened bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	recorded, err := s.cfg.Store.RunPullRequests(ctx, run.ID)
	if err != nil {
		slog.Warn("sshd: read run pull requests", "run", run.ID, "error", err)
		return
	}
	var prior *store.RunPullRequest
	for _, candidate := range recorded {
		if candidate.Repository == pr.Repository && candidate.Number == pr.Number {
			prior = candidate
		}
	}
	record := s.cfg.Store.ObserveRunPullRequest
	if opened {
		record = s.cfg.Store.RecordRunPullRequest
	}
	if err = record(ctx, pr); err != nil {
		slog.Warn("sshd: record run pull request", "run", run.ID, "error", err)
		return
	}
	if opened && prior == nil || prior != nil && prChanged(prior, pr) {
		s.publishRunPR(ctx, run, pr.RepoWorkspace, pr.Number, pr.URL, pr.State, pr.MergedAt)
	}
}

// prChanged reports whether an observation changes a recorded pull request,
// whose merged state is final.
func prChanged(recorded, observed *store.RunPullRequest) bool {
	return recorded.State != "merged" && recorded.State != observed.State || recorded.MergedAt == nil && observed.MergedAt != nil ||
		observed.Title != "" && observed.Title != recorded.Title || observed.Draft != nil && *observed.Draft != (recorded.Draft != nil && *recorded.Draft) ||
		observed.HeadBranch != "" && observed.HeadBranch != recorded.HeadBranch || observed.BaseBranch != "" && observed.BaseBranch != recorded.BaseBranch
}

// publishRunPR tells clients to re-read a run's pull request. A failure is
// only logged, like recordPR's: the GitHub side already happened.
func (s *Server) publishRunPR(ctx context.Context, run domain.Run, repo domain.WorkspaceID, number int, url, state string, mergedAt *time.Time) {
	if s.cfg.Bus == nil {
		return
	}
	if _, err := s.cfg.Bus.Publish(ctx, events.Event{WorkspaceID: run.WorkspaceID, RunID: run.ID, Payload: events.RunPRPayload{
		RunID: run.ID, Repo: repo, Number: number, URL: url, State: state, MergedAt: mergedAt,
	}}); err != nil {
		slog.Warn("sshd: publish run pull request", "run", run.ID, "error", err)
	}
}

// recordedPRStatus answers run.pr.status for a finished run whose container
// is gone from the pull requests it opened through run.pr.create. Each one
// not yet seen merged, or recorded without a title, is looked up again with
// the gh login in the home the run's container mounted, the one gh used
// there, so a merge after the run finished is still recorded. A run with
// none recorded keeps the error that it has no live environment.
func (s *Server) recordedPRStatus(ctx context.Context, call runRepoCall, p protocol.RunPRStatusParams, liveErr error) (protocol.RunPRStatusResult, *protocol.Error) {
	prs, err := s.cfg.Store.RunPullRequests(ctx, domain.RunID(p.RunID))
	if err != nil {
		return protocol.RunPRStatusResult{}, rpcError(err)
	}
	repository := strings.ToLower(p.Target.Repository)
	prs = slices.DeleteFunc(prs, func(pr *store.RunPullRequest) bool {
		return pr.RepoWorkspace != call.repoOwner() || repository != "" && pr.Repository != repository
	})
	if len(prs) == 0 {
		return protocol.RunPRStatusResult{}, rpcError(liveErr)
	}
	result := protocol.RunPRStatusResult{Repo: p.Repo, AccountMemberID: string(call.account)}
	for _, pr := range prs {
		if pr.State == "merged" && pr.Title != "" || s.cfg.Services.GitHub == nil {
			continue
		}
		identity, observed, lookupErr := s.cfg.Services.GitHub.PullRequest(ctx, call.home, pr.Repository, pr.Number)
		if lookupErr != nil {
			// A merged pull request is only read for the title it was recorded without.
			if pr.State != "merged" {
				result.Error = repoError(lookupErr)
			}
			continue
		}
		result.Identity = identity.Login
		recorded := *pr
		setObserved(pr, observed)
		if err := s.cfg.Store.ObserveRunPullRequest(ctx, pr); err != nil {
			return protocol.RunPRStatusResult{}, rpcError(err)
		}
		if prChanged(&recorded, pr) {
			s.publishRunPR(ctx, call.run, pr.RepoWorkspace, pr.Number, pr.URL, pr.State, pr.MergedAt)
		}
	}
	latest := prs[0]
	result.PullRequest = &protocol.RunPullRequest{Number: latest.Number, URL: latest.URL, State: latest.State, Repository: latest.Repository, MergedAt: latest.MergedAt}
	return result, nil
}

func (s *Server) runPRFeedback(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	var p protocol.RunPRFeedbackParams
	if err := decodeRunRepo(raw, &p); err != nil {
		return nil, err
	}
	call, err := s.runRepoAuthority(ctx, member, p.RunID, p.Repo, false, false)
	feedback := runrepo.PRFeedback{Checks: []protocol.RunPRCheck{}, Comments: []protocol.RunPRComment{}, Reviews: []protocol.RunPRReview{}, ReviewComments: []protocol.RunPRReviewComment{}}
	if errors.Is(err, scheduler.ErrNoLiveEnvironment) && (call.run.Status.Terminal() || s.noSandbox(call.run.ID)) {
		status, perr := s.recordedPRStatus(ctx, call, protocol.RunPRStatusParams{RunID: p.RunID, Repo: p.Repo, Target: p.Target}, err)
		if perr != nil {
			return nil, perr
		}
		out := protocol.RunPRFeedbackResult{Repo: p.Repo, Identity: status.Identity, AccountMemberID: status.AccountMemberID, PullRequest: status.PullRequest,
			Checks: feedback.Checks, Comments: feedback.Comments, Reviews: feedback.Reviews, ReviewComments: feedback.ReviewComments, CommentsUnavailable: true, Error: status.Error}
		if s.cfg.Services.GitHub == nil {
			out.Error = strings.TrimSuffix("checks and review feedback need the session's environment, which is gone: "+err.Error()+"; "+status.Error, "; ")
			return out, nil
		}
		// With the run's environment gone, the server reads GitHub with the
		// login of the run's home, as gh in it did; comments need the run.
		if p.Limit < 0 || p.Limit > protocol.MaxRunPRFeedbackEntries {
			return nil, invalidParams(fmt.Sprintf("limit must be between 1 and %d (or zero for the default)", protocol.MaxRunPRFeedbackEntries))
		}
		pr := status.PullRequest
		account, snap, snapErr := s.cfg.Services.GitHub.MemberPullRequestSnapshot(ctx, call.home, pr.Repository, pr.Number,
			func(ctx context.Context) error { return call.authorize(ctx, false) })
		if errors.Is(snapErr, permissions.ErrDenied) {
			return nil, rpcError(snapErr)
		}
		var reviewsErr *githubservice.ReviewsError
		if snapErr != nil && !errors.As(snapErr, &reviewsErr) {
			out.Error = strings.TrimSuffix("read checks and reviews from GitHub: "+repoError(snapErr)+"; "+status.Error, "; ")
			return out, nil
		}
		// The pull request is described from the same read as its checks.
		out.Identity = account.Login
		out.PullRequest = &protocol.RunPullRequest{Number: pr.Number, URL: cmp.Or(snap.URL, pr.URL), State: snap.State, Title: snap.Title, Draft: snap.Draft,
			Repository: pr.Repository, BaseBranch: snap.BaseRef, HeadOID: snap.HeadSHA, MergedAt: snap.MergedAt}
		out.Checks, out.Reviews, out.Truncated = snapshotFeedback(snap, cmp.Or(p.Limit, protocol.MaxRunPRFeedbackEntries))
		if reviewsErr != nil {
			out.ReviewsUnavailable = true
			out.Error = strings.TrimSuffix("read reviews from GitHub: "+repoError(reviewsErr.Err)+"; "+status.Error, "; ")
		}
		return out, nil
	}
	if err != nil {
		return nil, rpcError(err)
	}
	switch read, carried, carryErr := s.carriedRunPRRead(ctx, call, protocol.MethodRunPRFeedback, p.Repo); {
	case carryErr != nil:
		return nil, rpcError(carryErr)
	case carried:
		return read, nil
	}
	perr, err := s.prDefaults(ctx, call, &p.Expected, &p.Target)
	if perr != nil {
		return nil, perr
	}
	if err == nil {
		err = call.native.CheckExpected(ctx, call.execution, p.Expected)
	}
	if err == nil {
		feedback, err = call.native.PRFeedback(ctx, call.execution, runrepo.PRTarget(p.Target), p.Limit)
	}
	if feedback.PullRequest != nil {
		s.recordPR(ctx, call, feedback.PullRequest, false)
	}
	return protocol.RunPRFeedbackResult{Repo: p.Repo, Identity: feedback.Identity, AccountMemberID: string(call.account), PullRequest: publicPR(feedback.PullRequest), Checks: feedback.Checks, Comments: feedback.Comments, Reviews: feedback.Reviews, ReviewComments: feedback.ReviewComments, Mergeable: feedback.Mergeable, MergeStateStatus: feedback.MergeStateStatus, Truncated: feedback.Truncated, Output: runrepo.FailureOutput(feedback.Output, err), Error: repoError(err), Actual: repoActual(err)}, nil
}

func (s *Server) runGitLog(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	var p protocol.RunGitLogParams
	if err := decodeRunRepo(raw, &p); err != nil {
		return nil, err
	}
	call, err := s.runRepoAuthority(ctx, member, p.RunID, p.Repo, false, true)
	if err != nil {
		return nil, rpcError(err)
	}
	log, err := call.native.Log(ctx, call.execution, runrepo.LogRequest{BaseBranch: call.repo.BaseBranch, ForkPoint: call.repo.BaseCommit, Limit: p.Limit})
	log.Repo = p.Repo
	log.Output = runrepo.FailureOutput(log.Output, err)
	log.Error = repoError(err)
	return log, nil
}

func (s *Server) runPRMerge(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	var p protocol.RunPRMergeParams
	if err := decodeRunRepo(raw, &p); err != nil {
		return nil, err
	}
	if (p.Repository == "") != (p.Number == 0) {
		return nil, invalidParams("repository and number must be given together")
	}
	call, err := s.runRepoAuthority(ctx, member, p.RunID, p.Repo, true, false)
	if err != nil {
		return nil, rpcError(err)
	}
	switch result, carried, carryErr := s.carriedRunPRMerge(ctx, member, call, p); {
	case carryErr != nil:
		return nil, rpcError(carryErr)
	case carried:
		return result, nil
	}
	if p.Repository == "" {
		prs, listErr := s.cfg.Store.RunPullRequests(ctx, call.run.ID)
		if listErr != nil {
			return nil, rpcError(listErr)
		}
		prs = slices.DeleteFunc(prs, func(pr *store.RunPullRequest) bool { return pr.RepoWorkspace != call.repoOwner() })
		if len(prs) == 0 {
			return nil, invalidParams("session has no recorded pull request; pass repository and number")
		}
		p.Repository, p.Number = prs[0].Repository, prs[0].Number
	}
	merged, err := call.native.MergePR(ctx, call.execution, runrepo.PRMergeRequest{Repository: p.Repository, Number: p.Number, Method: p.Method, ExpectedHead: p.ExpectedHead, ExpectedLogin: p.ExpectedLogin, ExpectedBase: p.ExpectedBase})
	if merged.PullRequest != nil {
		s.recordPR(ctx, call, merged.PullRequest, false)
	}
	return protocol.RunPRMergeResult{Repo: p.Repo, Identity: merged.Identity, AccountMemberID: string(call.account), PullRequest: publicPR(merged.PullRequest), Merged: merged.PullRequest != nil && merged.PullRequest.State == "merged", Output: runrepo.FailureOutput(merged.Output, err), Error: repoError(err)}, nil
}
