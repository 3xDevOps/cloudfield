package ops

import (
	"context"
	"fmt"
	"strconv"
	"time"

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
	CheckRunID int64  `json:"check_run_id,omitempty" jsonschema:"for check_log, a checks[].id from details"`
	TailBytes  int    `json:"tail_bytes,omitempty" jsonschema:"for check_log, the log's last bytes to read: default 16384, at most 65536"`
}

var pullRequestOps = []Op{
	opOf("aether_pull_request", "Read a pull request", "", true, nextRuns,
		"Use this when the user asks about a pull request's size, changed files or checks (details), why a check failed (check_log: its output, annotations and log tail), or where it stands in the merge queue (queue): a session's by run_id, or one in a workspace's own GitHub repository by repository and number. Reads with the member's own GitHub sign-in, named in read_as."+untrustedRule, readPullRequest).
		enum("action", "details", "check_log", "queue").offer(TierRead).behindAccess().calling(protocol.MethodPRDetails, protocol.MethodPRCheckLog, protocol.MethodPRQueue),
}

func readPullRequest(ctx context.Context, c calls, in pullRequestInput) (string, any, error) {
	target := protocol.PRTarget{RunID: in.RunID, Repo: in.Repo, Repository: in.Repository, Number: in.Number}
	switch in.Action {
	case "check_log":
		return readCheckLog(ctx, c, protocol.PRCheckLogParams{PRTarget: target, CheckRunID: in.CheckRunID, TailBytes: in.TailBytes})
	case "queue":
		return readQueue(ctx, c, target)
	}
	var res protocol.PRDetailsResult
	if err := c.read(ctx, protocol.MethodPRDetails, protocol.PRDetailsParams{PRTarget: target,
		Files: in.Files, FilesPage: in.FilesPage}, &res); err != nil {
		return "", nil, err
	}
	for i := range res.Checks {
		res.Checks[i].Name, res.Checks[i].App = clip(res.Checks[i].Name, maxReport), clip(res.Checks[i].App, maxReport)
	}
	untrusted := map[string]any{"title": clip(res.Title, maxText), "checks": res.Checks}
	out := map[string]any{"repository": res.Repository, "number": res.Number, "state": res.State, "head": res.Head,
		"additions": res.Additions, "deletions": res.Deletions, "changed_files": res.ChangedFiles,
		"checks_total": res.ChecksTotal, "read_as": res.ReadAs, "account": res.Account, "untrusted": untrusted}
	if in.Files {
		for i := range res.Files {
			res.Files[i].Path = clip(res.Files[i].Path, maxReport)
		}
		untrusted["files"] = res.Files
		if res.NextFilesPage > 0 {
			out["next_files_page"] = res.NextFilesPage
		}
	}
	return fmt.Sprintf("Pull request %s#%d is %s: +%d -%d in %d files, %d checks, read as %s.",
		res.Repository, res.Number, res.State, res.Additions, res.Deletions, res.ChangedFiles, res.ChecksTotal, res.ReadAs), out, nil
}

func readCheckLog(ctx context.Context, c calls, p protocol.PRCheckLogParams) (string, any, error) {
	var res protocol.PRCheckLogResult
	if err := c.read(ctx, protocol.MethodPRCheckLog, p, &res); err != nil {
		return "", nil, err
	}
	out := map[string]any{"repository": res.Repository, "number": res.Number, "check_run_id": res.CheckRunID,
		"status": res.Status, "conclusion": res.Conclusion, "details_url": res.DetailsURL, "read_as": res.ReadAs, "account": res.Account,
		"untrusted": map[string]any{"name": clip(res.Name, maxReport), "app": clip(res.App, maxReport), "title": clip(res.Title, maxText),
			"summary": res.Summary, "annotations": res.Annotations, "log_tail": res.LogTail}}
	if res.LogCut {
		out["log_cut"] = true
	}
	if res.NoLog != "" {
		out["no_log"] = res.NoLog
	}
	return fmt.Sprintf("Check %d on %s#%d is %s %s: %d annotations, %d bytes of log, read as %s.", res.CheckRunID,
		res.Repository, res.Number, res.Status, res.Conclusion, len(res.Annotations), len(res.LogTail), res.ReadAs), out, nil
}

func readQueue(ctx context.Context, c calls, target protocol.PRTarget) (string, any, error) {
	var res protocol.PRQueueResult
	if err := c.read(ctx, protocol.MethodPRQueue, target, &res); err != nil {
		return "", nil, err
	}
	type entry struct {
		Position   int       `json:"position"`
		Number     int       `json:"number,omitempty"`
		State      string    `json:"state"`
		EnqueuedAt time.Time `json:"enqueued_at"`
	}
	entries, titles := make([]entry, 0, len(res.Entries)), map[string]string{}
	for _, e := range res.Entries {
		entries = append(entries, entry{Position: e.Position, Number: e.Number, State: e.State, EnqueuedAt: e.EnqueuedAt})
		if e.Number > 0 && e.Title != "" {
			titles[strconv.Itoa(e.Number)] = clip(e.Title, maxText)
		}
	}
	out := map[string]any{"repository": res.Repository, "number": res.Number, "head": res.Head, "queued": res.Queued,
		"can_merge": res.CanMerge, "computing": res.Computing, "entries": entries, "entries_total": res.EntriesTotal,
		"read_as": res.ReadAs, "account": res.Account, "untrusted": map[string]any{"titles": titles}}
	if res.Removal != nil {
		out["removal"] = res.Removal
	}
	canMerge := "can merge " + strconv.FormatBool(res.CanMerge)
	if res.Computing {
		canMerge = "GitHub is still working out whether it can merge"
	}
	return fmt.Sprintf("Pull request %s#%d: queued %t, %s; %d entries in its base branch's merge queue, read as %s.",
		res.Repository, res.Number, res.Queued, canMerge, res.EntriesTotal, res.ReadAs), out, nil
}
