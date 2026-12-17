package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/github"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

const publishUsage = "cloudfield publish <session-id> [--repo <workspace>] [--push-only | --pr]"

func init() {
	register(command{
		name:  "publish",
		short: "push commits without force; on GitHub, open or update a pull request unless you choose --push-only",
		usage: publishUsage,
		example: "cloudfield publish run-d6ay38tj8j\n" +
			"cloudfield publish run-d6ay38tj8j --push-only\n" +
			"cloudfield publish run-d6ay38tj8j --repo app --pr",
		flags: true,
		run:   runPublish,
	})
}

type publishOptions struct {
	repo     string
	pushOnly bool
	pr       bool
}

func runPublish(args []string) error {
	fs := newFlagSet("publish")
	var opts publishOptions
	fs.StringVar(&opts.repo, "repo", "", "publish this extra repository of a multi-repo session, by workspace ID or name (default: the primary)")
	fs.BoolVar(&opts.pushOnly, "push-only", false, "push commits without looking up or opening a pull request")
	fs.BoolVar(&opts.pr, "pr", false, "push and open or update a GitHub pull request (default for a new branch or a session started from a pull request; otherwise choose --pr or --push-only)")
	const usage = "usage: " + publishUsage
	runID, err := parseLeadingArg(fs, args)
	if err != nil {
		return fmt.Errorf("%w\n%s", err, named(usage))
	}
	if runID == "" {
		return errors.New(named(usage))
	}
	if opts.pushOnly && opts.pr {
		return errors.New("choose either --push-only or --pr")
	}
	return withControl(func(c *protocol.Client) error {
		return publish(c, os.Stdout, os.Stderr, runID, opts)
	})
}

func repoFailure(retry, message string, out protocol.RunRepoCommandOutput, actual *protocol.RunGitExpected) error {
	lines := []string{message}
	for _, s := range []string{out.Stderr, out.Stdout} {
		if s = strings.TrimSpace(s); s != "" {
			lines = append(lines, s)
		}
	}
	if actual != nil {
		lines = append(lines, fmt.Sprintf("the checkout is now on %s at %s; review it, then run %s again", actual.Branch, actual.Head, retry))
	}
	return errors.New(strings.Join(lines, "\n"))
}

// publishGap words each gap as web/src/routes/diff/publish-push.tsx does.
func publishGap(runID, retry string, st protocol.RunGitStatusResult, push protocol.RunGitPushTarget) error {
	terminal := fmt.Sprintf(named("in the session's terminal (cloudfield attach %s), then run %s again"), runID, retry)
	switch {
	case len(st.Remotes) == 0:
		return fmt.Errorf("this checkout has no remote. Add one with git %s", terminal)
	case push.Remote == "":
		return fmt.Errorf(named("this workspace sets no checkout Origin, so no destination is chosen for you. Set one with cloudfield workspace origin <url>, or set the branch's upstream with git %s"), terminal)
	case push.Repository == "":
		return fmt.Errorf("remote %s does not have exactly one push URL. Leave one with git remote set-url %s", push.Remote, terminal)
	}
	return nil
}

func publish(c *protocol.Client, w, notes io.Writer, runID string, opts publishOptions) error {
	r, err := getRun(c, runID)
	if err != nil {
		return err
	}
	retry := named("cloudfield publish ") + r.ID
	if opts.repo != "" {
		retry = verbatimCommand() + " publish " + r.ID + " --repo " + shellquote.Quote(opts.repo)
	}
	if opts.pushOnly {
		retry += " --push-only"
	} else if opts.pr {
		retry += " --pr"
	}
	if !domain.RunStatus(r.Status).Live() {
		return fmt.Errorf(named("session %s is %s and publishing needs its sandbox: cloudfield resume %s, then %s. Either way cloudfield pull %s fetches the branch"), r.ID, r.Status, r.ID, retry, r.ID)
	}
	var list protocol.WorkspaceListResult
	if err := c.Call(protocol.MethodWorkspaceList, struct{}{}, &list); err != nil {
		return err
	}
	repo, wsID, base := "", r.WorkspaceID, r.BaseBranch
	backup, startPR := r.Branch, r.StartPR
	if opts.repo != "" {
		id, err := workspaceIDIn(list.Workspaces, opts.repo)
		if err != nil {
			return fmt.Errorf("--repo %s: %w", opts.repo, err)
		}
		if id != r.WorkspaceID {
			j := slices.IndexFunc(r.Repos, func(rr protocol.RunRepo) bool { return rr.WorkspaceID == id })
			if j < 0 {
				return fmt.Errorf("--repo %s is not one of session %s's repos", opts.repo, r.ID)
			}
			repo, wsID, base = id, id, r.Repos[j].BaseBranch
			backup, startPR = r.Repos[j].Branch, nil
		}
	}
	i := slices.IndexFunc(list.Workspaces, func(ws protocol.Workspace) bool { return ws.ID == wsID })
	if i < 0 {
		return fmt.Errorf("workspace %s of session %s not found", wsID, r.ID)
	}
	ws := list.Workspaces[i]
	base = cmp.Or(base, ws.BaseBranch)

	var st protocol.RunGitStatusResult
	if err := c.Call(protocol.MethodRunGitStatus, protocol.RunGitStatusParams{Repo: repo, RunID: r.ID}, &st); err != nil {
		return err
	}
	if st.Error != "" {
		return repoFailure(retry, st.Error, st.Output, nil)
	}
	if st.Detached || st.Branch == "" {
		return fmt.Errorf(named("the checkout is on a detached HEAD at %s. Check out a branch in the session's terminal (cloudfield attach %s), then run %s again"), st.Head, r.ID, retry)
	}
	// A continued checkout starts at the tip we may need to publish, not
	// at the review base. Use the live branch even before the next snapshot.
	if repo == "" && (backup == "" || st.Branch == backup) && st.Head == r.BaseCommit {
		if len(st.Changes) > 0 {
			return fmt.Errorf(named("session %s's branch %s has no commit beyond its base %s, and %s uncommitted; publish pushes commits only. Ask the agent to commit (cloudfield message %s \"commit your changes\"), then run %s again"), r.ID, st.Branch, r.BaseCommit, plural(len(st.Changes), "change"), r.ID, retry)
		}
		return fmt.Errorf("session %s's branch %s has no commit beyond its base %s; nothing to publish", r.ID, st.Branch, r.BaseCommit)
	}
	push := protocol.DefaultPushTarget(st.Remotes, st.Upstream, st.Branch, ws.Origin != "")
	var target protocol.RunPRTarget
	if startPR != nil && st.Branch != startPR.HeadBranch {
		if !opts.pr && !opts.pushOnly {
			return fmt.Errorf("the checkout is now on %s, not pull request #%d's branch %s; switch back or choose --push-only or --pr for the current branch", st.Branch, startPR.Number, startPR.HeadBranch)
		}
		startPR = nil
	}
	if startPR != nil {
		push = prHeadPush(st, push, startPR.HeadRepository)
		if push.Repository == "" {
			return fmt.Errorf(named("pull request #%d needs a push remote for %s:%s. In the session's terminal (cloudfield attach %s), run git remote add pr-%d https://github.com/%s.git, then run %s again"), startPR.Number, startPR.HeadRepository, startPR.HeadBranch, r.ID, startPR.Number, startPR.HeadRepository, retry)
		}
		if !opts.pushOnly {
			target = protocol.RunPRTarget{Repository: startPR.Repository, BaseBranch: startPR.BaseBranch, HeadRepository: startPR.HeadRepository, HeadBranch: startPR.HeadBranch}
		}
	} else {
		if err := publishGap(r.ID, retry, st, push); err != nil {
			return err
		}
		if !opts.pushOnly && !opts.pr && backup != "" && st.Branch != backup {
			return fmt.Errorf("the checkout is on %s, not the session backup %s. To push to %s/%s, run %s --push-only, or use --pr to open or update a pull request", st.Branch, backup, push.Remote, push.HeadBranch, retry)
		}
		if !opts.pushOnly {
			var mirror protocol.WorkspaceMirrorResult
			if err := c.Call(protocol.MethodWorkspaceMirrorStatus, protocol.WorkspaceMirrorParams{WorkspaceID: wsID}, &mirror); err != nil {
				return err
			}
			target = protocol.DefaultPRTarget(push, base, mirror.SourceURL)
			if target == (protocol.RunPRTarget{}) && opts.pr {
				return fmt.Errorf("--pr needs a github.com push remote; %s is not one", push.Remote)
			}
			if target.HeadBranch != "" && target.HeadBranch == target.BaseBranch && github.SameRepository(target.HeadRepository, target.Repository) {
				return fmt.Errorf("cannot open a pull request from %s:%s into itself; use --push-only to push directly", target.Repository, target.HeadBranch)
			}
		}
	}
	if len(st.Changes) > 0 {
		_, _ = fmt.Fprintf(notes, named("%s not pushed; cloudfield message %s asks the agent to commit them\n"), plural(len(st.Changes), "uncommitted change"), r.ID)
	}
	expected := protocol.RunGitExpected{Branch: st.Branch, Head: st.Head}

	var found protocol.RunPRStatusResult
	if target != (protocol.RunPRTarget{}) {
		if err := c.Call(protocol.MethodRunPRStatus, protocol.RunPRStatusParams{Repo: repo, RunID: r.ID, Expected: expected, Target: target}, &found); err != nil {
			return err
		}
		if found.Error != "" || found.Actual != nil {
			return repoFailure(retry, cmp.Or(found.Error, "the checkout moved"), found.Output, found.Actual)
		}
		if pr := found.PullRequest; pr != nil && strings.EqualFold(pr.State, "merged") && pr.HeadOID == st.Head && st.Head != "" && (startPR == nil || startPR.Number == pr.Number) {
			_, writeErr := fmt.Fprintf(w, "pull request #%d is merged: %s\n", pr.Number, pr.URL)
			return writeErr
		}
		if startPR != nil && (!prInReview(found.PullRequest) || found.PullRequest.Number != startPR.Number) {
			return fmt.Errorf("no open pull request #%d from %s:%s into %s:%s; check the pull request on GitHub before pushing", startPR.Number, target.HeadRepository, target.HeadBranch, target.Repository, target.BaseBranch)
		}
		opening := !prInReview(found.PullRequest)
		if opening && strings.TrimSpace(st.HeadSubject) == "" {
			return fmt.Errorf(named("a pull request needs a title, and the head commit %s has no subject. Amend it in the session's terminal (cloudfield attach %s), then run %s again"), st.Head, r.ID, retry)
		}
		if opening && found.Identity == "" {
			detail := ""
			if st.IdentityError != "" {
				detail = " (" + st.IdentityError + ")"
			}
			return fmt.Errorf(named("a pull request is opened with the session account's GitHub login, and it has none%s. Connect GitHub (gh auth login in cloudfield terminal, then cloudfield github connect), then run %s again"), detail, retry)
		}
	}

	var pushed protocol.RunGitPushResult
	if err := c.Call(protocol.MethodRunGitPush, protocol.RunGitPushParams{Repo: repo, RunID: r.ID, Expected: expected, Target: push}, &pushed); err != nil {
		return err
	}
	if !pushed.Pushed {
		return repoFailure(retry, cmp.Or(pushed.Error, "the push was refused"), pushed.Output, pushed.Actual)
	}
	if _, err := fmt.Fprintf(w, "pushed commit %.8s to %s as branch %s (never a force push)\n", pushed.Head, pushed.Target.Repository, pushed.Target.HeadBranch); err != nil {
		return err
	}
	switch {
	case opts.pushOnly:
		return nil
	case target == (protocol.RunPRTarget{}):
		_, err := fmt.Fprintf(w, "no pull request opened: %s is not a github.com repository\n", push.Repository)
		return err
	case prInReview(found.PullRequest):
		pr := found.PullRequest
		_, err := fmt.Fprintf(w, "pull request #%d is %s: %s\n", pr.Number, strings.ToLower(pr.State), pr.URL)
		return err
	}

	var created protocol.RunPRCreateResult
	if err := c.Call(protocol.MethodRunPRCreate, protocol.RunPRCreateParams{Repo: repo, RunID: r.ID, Expected: expected, Target: target,
		Title: st.HeadSubject, ExpectedLogin: found.Identity}, &created); err != nil {
		return err
	}
	switch {
	case created.PullRequest != nil:
		verb := "opened"
		if !created.Created {
			verb = "found"
		}
		_, err := fmt.Fprintf(w, "%s pull request #%d into %s:%s: %s\n", verb, created.PullRequest.Number, target.Repository, target.BaseBranch, created.PullRequest.URL)
		return err
	case created.CreationUncertain:
		return repoFailure(retry, fmt.Sprintf("creation outcome is uncertain: %s\nthe push stands. Run %s again: it looks for the pull request before it opens one", created.Error, retry), created.Output, created.Actual)
	}
	return repoFailure(retry, cmp.Or(created.Error, "the pull request was not opened")+"\nthe push stands", created.Output, created.Actual)
}

func prHeadPush(st protocol.RunGitStatusResult, push protocol.RunGitPushTarget, headRepository string) protocol.RunGitPushTarget {
	if github.SameRepository(protocol.GitHubRemoteRepository(push.Repository), headRepository) {
		push.HeadBranch = st.Branch
		return push
	}
	for _, remote := range st.Remotes {
		if len(remote.PushURLs) == 1 && github.SameRepository(protocol.GitHubRemoteRepository(remote.PushURLs[0]), headRepository) {
			return protocol.RunGitPushTarget{Remote: remote.Name, Repository: remote.PushURLs[0], HeadBranch: st.Branch}
		}
	}
	return protocol.RunGitPushTarget{}
}

func prInReview(pr *protocol.RunPullRequest) bool {
	return pr != nil && strings.EqualFold(pr.State, "open")
}
