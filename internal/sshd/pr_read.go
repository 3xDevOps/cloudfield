package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	githubservice "github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerMethod(protocol.MethodPRDetails, (*Server).prDetails)
}

func errOnlyOwnRepository() *protocol.Error {
	return &protocol.Error{Code: protocol.CodeNotFound, Message: "not found: only a workspace's own repository"}
}

// prRead is the pull request a pr.* read names, read with the caller's own
// GitHub sign-in; account is "session" when the caller launched the
// session that names it, "you" otherwise. check is the caller's authority,
// run before every GitHub request.
type prRead struct {
	repository string
	number     int
	account    string
	check      func(context.Context) error
}

// prTarget resolves t for member. A session's pull request is its latest
// recorded one for the named repository's workspace, with run.pr.feedback's
// authority, and a session member does not reach reads as a missing one
// before its repo is looked at; one named by number must be in the origin
// of a workspace member reaches with View.
func (s *Server) prTarget(ctx context.Context, member domain.MemberID, t protocol.PRTarget) (prRead, *protocol.Error) {
	if s.cfg.Services.GitHub == nil {
		return prRead{}, &protocol.Error{Code: protocol.CodeUnavailable, Message: "GitHub reads are not available"}
	}
	if t.RunID == "" {
		if t.Repository == "" || t.Number <= 0 || t.Repo != "" {
			return prRead{}, invalidParams("give run_id, or repository and number")
		}
		repository := strings.ToLower(t.Repository)
		check := func(ctx context.Context) error { return s.ownRepository(ctx, member, repository) }
		if err := check(ctx); err != nil {
			return prRead{}, rpcError(err)
		}
		return prRead{repository: repository, number: t.Number, account: "you", check: check}, nil
	}
	if t.Repository != "" || t.Number != 0 {
		return prRead{}, invalidParams("give run_id, or repository and number")
	}
	run, err := s.reachableRun(ctx, member, domain.RunID(t.RunID))
	if err != nil {
		return prRead{}, rpcError(err)
	}
	repo, err := repoView(run, t.Repo)
	if err != nil {
		return prRead{}, rpcError(err)
	}
	authorize := s.runRepoAuthorize(member, run, repo, t.Repo)
	check := func(ctx context.Context) error { return authorize(ctx, false) }
	if err = check(ctx); err != nil {
		return prRead{}, rpcError(err)
	}
	prs, err := s.cfg.Store.RunPullRequests(ctx, run.ID)
	if err != nil {
		return prRead{}, rpcError(err)
	}
	owner := runRepoCall{run: *run, repo: repo}.repoOwner()
	for _, pr := range prs {
		if pr.RepoWorkspace == owner {
			account := "you"
			if member == run.HomeMember() {
				account = "session"
			}
			return prRead{repository: pr.Repository, number: pr.Number, account: account, check: check}, nil
		}
	}
	return prRead{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("session %s has no recorded pull request", t.RunID)}
}

// ownRepository refuses repository, an owner/name in lower case, unless it
// is the GitHub origin of a workspace member reaches with View.
func (s *Server) ownRepository(ctx context.Context, member domain.MemberID, repository string) error {
	return s.lockAuthorization(func() error {
		if err := s.checkMember(ctx, member); err != nil {
			return err
		}
		actor, err := resolveActor(ctx, s.cfg.Store, member)
		if err != nil {
			return err
		}
		workspaces, err := s.reachableWorkspaces(ctx, actor)
		if err != nil {
			return err
		}
		for _, ws := range workspaces {
			if originRepository(ws.Origin) == repository && permissions.Check(permissions.View, actor, permissions.Target{Workspace: ws.ID}) == nil {
				return nil
			}
		}
		return errOnlyOwnRepository()
	})
}

// originRepository is origin's owner/name in lower case when it is a
// github.com repository, "" otherwise.
func originRepository(origin string) string {
	u, err := url.Parse(domain.NormalizeOrigin(origin))
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git"))
}

// prReadError is a failed GitHub read of method: a missing or rejected
// sign-in says it is the caller's own and where to connect one.
func prReadError(method string, err error) *protocol.Error {
	var typed *protocol.Error
	switch {
	case errors.As(err, &typed), errors.Is(err, permissions.ErrDenied), errors.Is(err, permissions.ErrNoAccess):
		return rpcError(err)
	case errors.Is(err, githubservice.ErrNoLogin), errors.Is(err, githubservice.ErrUnauthorized):
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: method + " reads with your GitHub sign-in: " + err.Error() + "; connect GitHub in Settings → GitHub or with cloudfield github connect"}
	case errors.Is(err, githubservice.ErrNotFound):
		return &protocol.Error{Code: protocol.CodeNotFound, Message: err.Error()}
	}
	return &protocol.Error{Code: protocol.CodeUnavailable, Message: err.Error()}
}

func (s *Server) prDetails(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.PRDetailsParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.FilesPage < 0 || p.FilesPage > 0 && !p.Files {
		return nil, invalidParams("files_page needs files and is 1 or more")
	}
	target, perr := s.prTarget(ctx, member, p.PRTarget)
	if perr != nil {
		return nil, perr
	}
	page := 0
	if p.Files {
		page = max(p.FilesPage, 1)
	}
	account, d, err := s.cfg.Services.GitHub.MemberPullDetails(ctx, member, target.repository, target.number, page, target.check)
	if err != nil {
		return nil, prReadError(protocol.MethodPRDetails, err)
	}
	out := protocol.PRDetailsResult{Repository: target.repository, Number: target.number, State: d.State, Title: d.Title, Head: d.HeadSHA,
		Additions: d.Additions, Deletions: d.Deletions, ChangedFiles: d.ChangedFiles, Checks: make([]protocol.PRCheckRun, 0, len(d.Checks)),
		ChecksTotal: d.ChecksTotal, NextFilesPage: d.NextFilesPage, ReadAs: account.Login, Account: target.account}
	for _, c := range d.Checks {
		out.Checks = append(out.Checks, protocol.PRCheckRun{ID: c.ID, Name: c.Name, Status: c.Status, Conclusion: c.Conclusion, App: c.App})
	}
	if p.Files {
		out.Files = make([]protocol.PRFile, 0, len(d.Files))
		for _, f := range d.Files {
			out.Files = append(out.Files, protocol.PRFile{Path: f.Path, Status: f.Status, Additions: f.Additions, Deletions: f.Deletions})
		}
	}
	line, perr := s.prLine(ctx, member, target.repository, target.number)
	if perr != nil {
		return nil, perr
	}
	if line != "" {
		out.Title = line
		for i := range out.Files {
			out.Files[i].Path = line
		}
	}
	return out, nil
}
