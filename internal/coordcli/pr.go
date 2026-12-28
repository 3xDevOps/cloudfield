package coordcli

import (
	"context"
	"io"
	"os/exec"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const prUsage = `usage: cloudfield-internal pr create --title <title> (--body <text> | --body-file <file>) [--head <commit>] [--base <branch>] [--draft] [--repo <workspace>]
       cloudfield-internal pr view [--checks] [--repo <workspace>]
       cloudfield-internal pr merge [--method squash|merge|rebase] [--repo <workspace>]

For a session the Assistant carries, which has no GitHub login: Cloudfield
opens, reads and merges this session's pull request on GitHub with its
person's login. Push first with git push origin HEAD:<branch>. pr create
opens it only when --head, git rev-parse HEAD when omitted, is the commit
you pushed, and returns the open pull request of this branch when there is
one. pr merge
asks the person, and the result is {"requested": "<request id>"}; you get a
message when they decide. A session that is not carried uses gh.
`

func prCommand(ctx context.Context, socket string, args []string, in io.Reader) (protocol.CarryPRResult, error) {
	var out protocol.CarryPRResult
	if len(args) == 0 {
		return out, usageError("pr requires a subcommand: create, view or merge")
	}
	fs := newFlags("pr " + args[0])
	repo := fs.String("repo", "", "an extra repository's workspace")
	var (
		method string
		params any
	)
	switch args[0] {
	case "create":
		title := fs.String("title", "", "the pull request's title")
		body := fs.String("body", "", "the pull request's description")
		bodyFile := fs.String("body-file", "", "a file holding the description; - reads standard input")
		base := fs.String("base", "", "the branch to merge into; the session's base branch when empty")
		draft := fs.Bool("draft", false, "open it as a draft")
		head := fs.String("head", "", "the commit you pushed; git rev-parse HEAD when empty")
		if err := parseFlags(fs, args[1:]); err != nil {
			return out, err
		}
		if *head == "" {
			rev, err := exec.CommandContext(ctx, "git", "rev-parse", "HEAD").Output()
			if err != nil {
				return out, usageError("pr create needs --head <commit> outside a git checkout: git rev-parse HEAD: " + err.Error())
			}
			*head = strings.TrimSpace(string(rev))
		}
		if *title == "" {
			return out, usageError("pr create requires --title")
		}
		if *body == "" && *bodyFile == "" {
			return out, usageError("pr create requires --body or --body-file")
		}
		text, err := resolveText(*body, *bodyFile, in, protocol.MaxRunPRBodyBytes)
		if err != nil {
			return out, err
		}
		method, params = protocol.MethodCarryPRCreate, protocol.CarryPRCreateParams{Repo: *repo, Head: *head, Title: *title, Body: text, Base: *base, Draft: *draft}
	case "view":
		checks := fs.Bool("checks", false, "also list the pull request's checks")
		if err := parseFlags(fs, args[1:]); err != nil {
			return out, err
		}
		method, params = protocol.MethodCarryPRView, protocol.CarryPRViewParams{Repo: *repo, Checks: *checks}
	case "merge":
		mergeMethod := fs.String("method", "", "squash, merge or rebase; squash when empty")
		if err := parseFlags(fs, args[1:]); err != nil {
			return out, err
		}
		switch *mergeMethod {
		case "", "squash", "merge", "rebase":
		default:
			return out, usageError("pr merge --method must be squash, merge or rebase")
		}
		method, params = protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{Repo: *repo, Method: *mergeMethod}
	default:
		return out, usageError("unknown pr subcommand " + args[0] + "; use create, view or merge")
	}
	if fs.NArg() != 0 {
		return out, usageError("pr " + args[0] + " takes no positional arguments")
	}
	err := coordtransport.Call(ctx, socket, method, params, &out)
	return out, err
}
