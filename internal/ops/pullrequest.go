package ops

import (
	"context"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type pullRequestInput struct {
	Action     string `json:"action"`
	RunID      string `json:"run_id,omitempty" jsonschema:"a session, for its latest pull request"`
	Repo       string `json:"repo,omitempty" jsonschema:"with run_id, a run_changes repos[].workspace_id"`
	Repository string `json:"repository,omitempty" jsonschema:"owner/name of a workspace's GitHub origin, with number"`
	Number     int    `json:"number,omitempty"`
	Files      bool   `json:"files,omitempty" jsonschema:"also list changed files, 100 a page"`
	FilesPage  int    `json:"files_page,omitempty" jsonschema:"a next_files_page"`
}

var pullRequestOps = []Op{
	opOf("aether_pull_request", "Read a pull request", "", true, nextRuns,
		"Use this when the user asks about a pull request's size, changed files or checks: a session's by run_id, or one in a workspace's own GitHub repository by repository and number. Reads with the member's own GitHub sign-in, named in read_as."+untrustedRule, readPullRequest).
		enum("action", "details").offer(TierRead).behindAccess().calling(protocol.MethodPRDetails),
}

func readPullRequest(ctx context.Context, c calls, in pullRequestInput) (string, any, error) {
	var res protocol.PRDetailsResult
	if err := c.read(ctx, protocol.MethodPRDetails, protocol.PRDetailsParams{
		PRTarget: protocol.PRTarget{RunID: in.RunID, Repo: in.Repo, Repository: in.Repository, Number: in.Number},
		Files:    in.Files, FilesPage: in.FilesPage}, &res); err != nil {
		return "", nil, err
	}
	out := map[string]any{"repository": res.Repository, "number": res.Number, "state": res.State, "head": res.Head,
		"additions": res.Additions, "deletions": res.Deletions, "changed_files": res.ChangedFiles,
		"checks": res.Checks, "checks_total": res.ChecksTotal, "read_as": res.ReadAs, "account": res.Account,
		"untrusted": map[string]any{"title": clip(res.Title, maxText)}}
	if in.Files {
		out["files"] = res.Files
		if res.NextFilesPage > 0 {
			out["next_files_page"] = res.NextFilesPage
		}
	}
	return fmt.Sprintf("Pull request %s#%d is %s: +%d -%d in %d files, %d checks, read as %s.",
		res.Repository, res.Number, res.State, res.Additions, res.Deletions, res.ChangedFiles, res.ChecksTotal, res.ReadAs), out, nil
}
