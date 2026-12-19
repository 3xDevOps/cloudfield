package ops

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const (
	nextRuns       = "call aether_list_sessions for session ids"
	nextWorkspaces = "call aether_list_workspaces for workspace ids"
	nextAttention  = "call aether_needs_attention for what is pending"
	defaultRows    = 20
	maxRows        = 100
	maxAttention   = 30
	maxText        = 600
	maxReport      = 200
	maxFeedback    = 300
)

type connectorListRunsInput struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	Mine        *bool  `json:"mine,omitempty"`
	ActiveOnly  bool   `json:"active_only,omitempty"`
	NeedsYou    bool   `json:"needs_you,omitempty"`
	Query       string `json:"query,omitempty"`
	Limit       int    `json:"limit,omitempty" jsonschema:"default 20"`
}

type runIDInput struct {
	RunID string `json:"run_id"`
}

type getRunInput struct {
	RunID          string `json:"run_id"`
	Evidence       bool   `json:"evidence,omitempty" jsonschema:"add PR, CI, review and report evidence"`
	IdempotencyKey string `json:"idempotency_key,omitempty" jsonschema:"answer only what became of your message with this key"`
}

type workspaceFilterInput struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
}

type activityInput struct {
	Period      string `json:"period,omitempty" jsonschema:"default today"`
	TimeZone    string `json:"time_zone,omitempty" jsonschema:"IANA zone; default UTC"`
	WorkspaceID string `json:"workspace_id,omitempty"`
}

type changesInput struct {
	RunID         string `json:"run_id"`
	Repo          string `json:"repo,omitempty" jsonschema:"a repos[].workspace_id"`
	CommitsOffset int    `json:"commits_offset,omitempty" jsonschema:"next_commits_offset"`
	IncludeDiff   bool   `json:"include_diff,omitempty"`
	DiffFile      int    `json:"diff_file,omitempty" jsonschema:"next_diff_file"`
}

type overlapsInput struct {
	RunID string `json:"run_id,omitempty"`
}

type memoryInput struct {
	WorkspaceID string `json:"workspace_id"`
	ID          string `json:"id,omitempty" jsonschema:"a note to show in full"`
	Words       string `json:"words,omitempty"`
	Kind        string `json:"kind,omitempty"`
	File        string `json:"file,omitempty" jsonschema:"citing this path"`
	All         bool   `json:"all,omitempty" jsonschema:"with replaced notes"`
}

var readOps = []Op{
	opOf("aether_list_workspaces", "List workspaces and agents", ScopeRead, true, "",
		"Use this when you need a workspace (repository) id or an agent to launch.", listWorkspaces).
		offer(TierRead).calling(protocol.MethodWorkspaceList, protocol.MethodAgentList),
	opOf("aether_list_sessions", "List sessions", ScopeRead, true, nextWorkspaces,
		"Use this when the user asks what is happening or about their sessions; query finds one by what it works on."+untrustedRule, listRuns).
		offer(TierRead).calling(protocol.MethodServerInfo, protocol.MethodWorkspaceList, protocol.MethodRunList, protocol.MethodAttentionList, protocol.MethodWorkspaceTimeline,
		protocol.MethodMemberList).
		defaultOn(Connector, "mine", true, "only sessions you launched; default true").
		defaultOn(Assistant, "mine", false, "only sessions the member launched; default false, every session they can see"),
	opOf("aether_get_session", "Get session", ScopeRead, true, nextRuns,
		"Use this when the user asks about one session."+untrustedRule, getRun).
		offer(TierRead).calling(protocol.MethodRunGet, protocol.MethodServerInfo, protocol.MethodAccountList, protocol.MethodAttentionList, protocol.MethodWorkspaceTimeline,
		protocol.MethodRunPRStatus, protocol.MethodRunChildren, protocol.MethodRunPRFeedback, protocol.MethodRunRoomList, protocol.MethodMemberList),
	opOf("aether_session_history", "Read session history", ScopeRead, true, nextRuns,
		"Use this when the user asks what a session said or did: its conversation or terminal, and reports."+untrustedRule, runHistory).
		enum("view", viewReports, viewMessages).
		offer(TierRead).calling(protocol.MethodRunGet, protocol.MethodWorkspaceTimeline, protocol.MethodRunACPHistory, protocol.MethodRunACPItem, protocol.MethodTerminalHistory, protocol.MethodRunReportGet),
	opOf("aether_needs_attention", "What needs me", ScopeRead, true, nextWorkspaces,
		"Use this when the user asks what needs them; each item names the tool that answers it."+untrustedRule, needsAttention).
		offer(TierRead).calling(protocol.MethodServerInfo, protocol.MethodAttentionList, protocol.MethodWorkspaceTimeline),
	opOf("aether_read_request", "Read a long request", ScopeRead, true, nextAttention,
		"Use this when aether_decide_approval says a permission request is longer than shown: read every part to the user."+untrustedRule, readRequest).
		offer(TierRead).behindAccess().calling(protocol.MethodAttentionList, protocol.MethodAttentionRequest),
	opOf("aether_activity_summary", "Activity summary", ScopeRead, true, "",
		"Use this when the user asks what their agents did in a period."+untrustedRule, activitySummary).
		enum("period", "today", "yesterday", "week").
		offer(TierRead).calling(protocol.MethodServerInfo, protocol.MethodInsightsGet, protocol.MethodWorkspaceTimeline),
	opOf("aether_session_changes", "Session changes", ScopeRead, true, nextRuns,
		"Use this when the user asks what a session changed: commits, predicted conflicts and, with include_diff, its diff."+untrustedRule, runChanges).
		offer(TierRead).calling(protocol.MethodRunGet, protocol.MethodRunGitLog, protocol.MethodRunEvidenceList, protocol.MethodRunGitDiff),
	opOf("aether_pr_status", "Pull request status", ScopeRead, true, nextRuns,
		"Use this when the user asks about a session's pull request, CI or reviews, before aether_pr_merge."+untrustedRule, prStatus).
		offer(TierRead).calling(protocol.MethodRunPRFeedback),
	opOf("aether_overlaps", "Overlapping sessions", ScopeRead, true, nextRuns,
		"Use this when coordinating agents: pairs of active sessions that touch the same files."+untrustedRule, overlaps).
		offer(TierRead).calling(protocol.MethodRunOverlaps, protocol.MethodServerInfo, protocol.MethodWorkspaceList, protocol.MethodRunList),
	opOf("aether_memory_search", "Search team memory", ScopeRead, true, nextWorkspaces,
		"Use this when the user asks what the team decided or learned in a workspace."+untrustedRule, memorySearch).
		enum("kind", "decision", "convention", "gotcha", "preference", "outcome").
		offer(TierRead).calling(protocol.MethodMemorySearch, protocol.MethodMemoryShow),
	opOf("search", "Search sessions", ScopeRead, true, "",
		"Use this when ChatGPT deep research needs sessions by words; in chat use aether_list_sessions."+searchRule, search).
		calling(protocol.MethodServerInfo, protocol.MethodRunList),
	opOf("fetch", "Fetch session", ScopeRead, true, "call search for ids",
		"Use this when deep research needs the full text of a search result."+searchRule, fetch).
		calling(protocol.MethodServerInfo, protocol.MethodRunGet, protocol.MethodWorkspaceTimeline),
}

func listWorkspaces(ctx context.Context, c calls, _ struct{}) (string, any, error) {
	var res protocol.WorkspaceListResult
	if err := c.read(ctx, protocol.MethodWorkspaceList, nil, &res); err != nil {
		return "", nil, err
	}
	var agents protocol.AgentListResult
	agentsErr := c.read(ctx, protocol.MethodAgentList, nil, &agents)
	type workspace struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		BaseBranch string `json:"base_branch"`
	}
	type agent struct {
		Name        string `json:"name"`
		Installed   bool   `json:"installed"`
		SignedIn    *bool  `json:"signed_in,omitempty"`
		SignedOut   string `json:"signed_out,omitempty"`
		Enhanced    bool   `json:"enhanced"`
		DefaultMode string `json:"default_mode"`
	}
	workspaces := make([]workspace, 0, len(res.Workspaces))
	for _, w := range res.Workspaces {
		workspaces = append(workspaces, workspace{ID: w.ID, Name: w.Name, BaseBranch: w.BaseBranch})
	}
	rows := make([]agent, 0, len(agents.Agents))
	for _, a := range agents.Agents {
		in, out := signedIn(a)
		rows = append(rows, agent{Name: a.Name, Installed: a.Installed, SignedIn: in, SignedOut: out,
			Enhanced: a.Enhanced != "none" && a.EnhancedInstalled, DefaultMode: a.DefaultMode})
	}
	out := map[string]any{"workspaces": workspaces, "agents": rows}
	if agentsErr != nil {
		out["agents_error"] = agentsErr.Error()
		return fmt.Sprintf("%d workspaces; reading agents failed: %v.", len(workspaces), agentsErr), out, nil
	}
	return fmt.Sprintf("%d workspaces, %d agents.", len(workspaces), len(rows)), out, nil
}

// runRow is a run in a list. Its title, the server's reason and the last
// report are written by agents, so they sit under untrusted; needs_you is
// a fixed label for the attention kind.
type runRow struct {
	ID          string `json:"id"`
	State       string `json:"state"`
	Activity    string `json:"activity,omitempty"`
	NeedsYou    string `json:"needs_you,omitempty"`
	WorkspaceID string `json:"workspace_id"`
	Workspace   string `json:"workspace,omitempty"`
	Harness     string `json:"harness"`
	CreatedAt   string `json:"created_at"`
	URL         string `json:"url,omitempty"`
	// OwnerID owns the session, ControllerID holds its control and
	// LaunchedByID launched it.
	OwnerID      string `json:"owner_id"`
	ControllerID string `json:"controller_id,omitempty"`
	LaunchedByID string `json:"launched_by_id,omitempty"`
	// WaitingUntil holds the specs of the session's pending wait conditions.
	WaitingUntil []string `json:"waiting_until,omitempty"`
	// OpenSubsessions and Waiting are set while the session's reported
	// success waits for its open subsessions before Finished: review.
	OpenSubsessions int      `json:"open_subsessions,omitempty"`
	Waiting         string   `json:"waiting,omitempty"`
	Untrusted       *runText `json:"untrusted,omitempty"`
}

type runText struct {
	Title      string `json:"title,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Warning    string `json:"warning,omitempty"`
	Wait       string `json:"wait,omitempty"`
	LastReport string `json:"last_report,omitempty"`
	// LastReportCut is set when last_report is shorter than the report.
	LastReportCut bool `json:"last_report_cut,omitempty"`
	// Owner, Controller and LaunchedBy are the display names of the row's
	// members, on the assistant's surface while assistant-access is on.
	Owner      string `json:"owner,omitempty"`
	Controller string `json:"controller,omitempty"`
	LaunchedBy string `json:"launched_by,omitempty"`
}

func runTitle(r protocol.Run) string {
	return cmp.Or(clip(r.Title, maxReport), clip(r.Task, 80))
}

func rowOf(r protocol.Run, l links, workspaces map[string]string) runRow {
	row := runRow{ID: r.ID, State: r.Status, Activity: r.Activity, WorkspaceID: r.WorkspaceID, Workspace: workspaces[r.WorkspaceID],
		Harness: r.Harness, CreatedAt: r.CreatedAt, URL: l.run(r.ID), OwnerID: r.MemberID, ControllerID: r.ControllerMemberID, LaunchedByID: r.LaunchedBy,
		Untrusted: &runText{Title: runTitle(r), Reason: clip(r.Reason, maxReport), Warning: clip(r.Warning, maxReport), Wait: clip(r.Wait.Text(time.Now()), maxReport)}}
	for _, w := range r.WaitConditions {
		if w.State == protocol.WaitPending {
			row.WaitingUntil = append(row.WaitingUntil, w.Spec)
		}
	}
	reported := domain.Run{Status: domain.RunStatus(r.Status), Activity: domain.RunActivity(r.Activity), Review: domain.RunReview(r.Review),
		OpenSubsessions: r.OpenSubsessions, ParentRunID: domain.RunID(r.ParentRunID), Detached: r.Detached}
	if reported.WaitsForSubsessions(false) {
		row.OpenSubsessions, row.Waiting = r.OpenSubsessions, "Reported success; waiting for 1 open subsession before Finished: review"
		if r.OpenSubsessions > 1 {
			row.Waiting = fmt.Sprintf("Reported success; waiting for %d open subsessions before Finished: review", r.OpenSubsessions)
		}
	}
	return row
}

// memberNames are the display names of the members the caller sees, by
// id, on the assistant's surface while assistant-access is on; nil
// otherwise.
func memberNames(ctx context.Context, c calls) (map[string]string, error) {
	if c.surface != Assistant || !c.access {
		return nil, nil
	}
	var res protocol.MemberListResult
	if err := c.read(ctx, protocol.MethodMemberList, nil, &res); err != nil {
		return nil, fmt.Errorf("read member names: %w", err)
	}
	names := make(map[string]string, len(res.Members))
	for _, m := range res.Members {
		names[m.ID] = clip(m.DisplayName, maxReport)
	}
	return names, nil
}

func (row *runRow) name(names map[string]string) {
	row.Untrusted.Owner, row.Untrusted.Controller, row.Untrusted.LaunchedBy = names[row.OwnerID], names[row.ControllerID], names[row.LaunchedByID]
}

// waitText is the part of a wait condition that can carry GitHub's or
// another agent's text: check names, a session's reason, read errors.
type waitText struct {
	ID                string `json:"id"`
	Summary           string `json:"summary,omitempty"`
	Detail            string `json:"detail,omitempty"`
	LastError         string `json:"last_error,omitempty"`
	LastDeliveryError string `json:"last_delivery_error,omitempty"`
}

func rowLimit(n int) int {
	if n <= 0 {
		return defaultRows
	}
	return min(n, maxRows)
}

func workspaceNames(ctx context.Context, read Call) (map[string]string, error) {
	var res protocol.WorkspaceListResult
	if err := read(ctx, protocol.MethodWorkspaceList, nil, &res); err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, w := range res.Workspaces {
		names[w.ID] = w.Name
	}
	return names, nil
}

func listRuns(ctx context.Context, c calls, in connectorListRunsInput) (string, any, error) {
	l, err := dashboardLinks(ctx, c.read)
	if err != nil {
		return "", nil, err
	}
	names, err := workspaceNames(ctx, c.read)
	if err != nil {
		return "", nil, err
	}
	params := struct {
		protocol.RunListParams
		Mine bool `json:"mine,omitempty"`
	}{protocol.RunListParams{WorkspaceID: in.WorkspaceID, ActiveOnly: in.ActiveOnly, Query: in.Query}, *in.Mine}
	var res protocol.RunListResult
	if err = c.read(ctx, protocol.MethodRunList, params, &res); err != nil {
		return "", nil, err
	}
	items, err := attention(ctx, c.read, in.WorkspaceID)
	if err != nil {
		return "", nil, err
	}
	waiting := map[string]string{}
	for _, it := range items {
		// A session's own row is its priority need; its questions only
		// stand for it when it has none.
		if _, set := waiting[it.RunID]; it.Kind != protocol.AttentionKindReady && (it.Kind != protocol.AttentionKindAsk || !set) {
			waiting[it.RunID] = attentionLabel(it)
		}
	}
	people, err := memberNames(ctx, c)
	if err != nil {
		return "", nil, err
	}
	slices.SortStableFunc(res.Runs, func(a, b protocol.Run) int { return strings.Compare(b.CreatedAt, a.CreatedAt) })
	rows, total := []runRow{}, 0
	for _, r := range res.Runs {
		label, needs := waiting[r.ID]
		if in.NeedsYou && !needs {
			continue
		}
		if !domain.RunStatus(r.Status).Terminal() || in.NeedsYou {
			total++
		}
		if len(rows) == rowLimit(in.Limit) {
			continue
		}
		row := rowOf(r, l, names)
		row.name(people)
		row.NeedsYou = label
		rows = append(rows, row)
	}
	// The answer holds one page of finished sessions; the history counts them all.
	for _, h := range res.History {
		if !in.NeedsYou {
			total += h.Finished
		}
	}
	if err := addLastReports(ctx, c.read, rows); err != nil {
		return "", nil, err
	}
	out := map[string]any{"runs": rows}
	summary := fmt.Sprintf("%d sessions.", total)
	if total > len(rows) {
		out["total"], out["truncated"] = total, true
		summary = fmt.Sprintf("%d of %d sessions.", len(rows), total)
	}
	return summary, out, nil
}

func addLastReports(ctx context.Context, read Call, rows []runRow) error {
	latest := map[string]report{}
	done := map[string]bool{}
	for _, row := range rows {
		if done[row.WorkspaceID] {
			continue
		}
		done[row.WorkspaceID] = true
		reps, err := reports(ctx, read, row.WorkspaceID, "")
		if err != nil {
			return err
		}
		for _, rep := range reps {
			if _, ok := latest[rep.RunID]; !ok {
				latest[rep.RunID] = rep
			}
		}
	}
	for i := range rows {
		if rep, ok := latest[rows[i].ID]; ok {
			rows[i].Untrusted.LastReport = rep.Outcome + ": " + clip(rep.Summary, maxReport)
			rows[i].Untrusted.LastReportCut = utf8.RuneCountInString(rep.Summary) > maxReport
		}
	}
	return nil
}

func getRunRecord(ctx context.Context, read Call, id string) (protocol.Run, error) {
	var res protocol.RunResult
	if err := read(ctx, protocol.MethodRunGet, protocol.RunIDParams{RunID: id}, &res); err != nil {
		return protocol.Run{}, err
	}
	return res.Run, nil
}

type report struct {
	RunID      string `json:"run_id,omitempty"`
	Outcome    string `json:"outcome"`
	Summary    string `json:"summary"`
	NextAction string `json:"next_action,omitempty"`
	At         string `json:"at"`
	// Cut says where the whole report is, when summary or next_action is cut.
	Cut  string `json:"cut,omitempty"`
	Body string `json:"body,omitempty"`
}

// timelineEvent is events.TypeTimeline, whose report entries every
// aether_report of any run is projected to.
const timelineEvent = "workspace.timeline"

// reports are the newest reports in a workspace's last 100 timeline
// entries, of one run when runID is set, newest first.
func reports(ctx context.Context, read Call, workspaceID, runID string) ([]report, error) {
	var res protocol.WorkspaceTimelineResult
	if err := read(ctx, protocol.MethodWorkspaceTimeline, protocol.WorkspaceTimelineParams{WorkspaceID: workspaceID, RunID: runID,
		Types: []string{timelineEvent}, Newest: true, Limit: maxRows}, &res); err != nil {
		return nil, err
	}
	out := []report{}
	for _, ev := range slices.Backward(res.Events) {
		var p struct {
			Kind       string `json:"kind"`
			Outcome    string `json:"outcome"`
			Summary    string `json:"summary"`
			NextAction string `json:"next_action"`
		}
		if json.Unmarshal(ev.Payload, &p) != nil || p.Kind != "report" {
			continue
		}
		rep := report{RunID: ev.RunID, Outcome: p.Outcome, Summary: clip(p.Summary, maxText),
			NextAction: clip(p.NextAction, maxText), At: ev.Time}
		if rep.Summary != p.Summary || rep.NextAction != p.NextAction {
			rep.Cut = wholeIn
		}
		out = append(out, rep)
	}
	return out, nil
}

type pullRequest struct {
	Number     int    `json:"number"`
	URL        string `json:"url"`
	State      string `json:"state"`
	Draft      bool   `json:"draft"`
	BaseBranch string `json:"base_branch,omitempty"`
	HeadOID    string `json:"head_oid,omitempty"`
	Repository string `json:"repository,omitempty"`
}

func prOf(p *protocol.RunPullRequest) *pullRequest {
	if p == nil {
		return nil
	}
	return &pullRequest{Number: p.Number, URL: p.URL, State: p.State, Draft: p.Draft, BaseBranch: p.BaseBranch, HeadOID: p.HeadOID, Repository: p.Repository}
}

// unpublishedBranch is a branch of a session with no sandbox Cloudfield
// has not published; git's error, which a commit hook can write, is under
// untrusted. Retry says Publish again tries it; RetryReason says why not.
// Kept says Cloudfield keeps the checkout that holds its work.
type unpublishedBranch struct {
	Branch      string `json:"branch"`
	Outcome     string `json:"outcome"`
	Head        string `json:"head,omitempty"`
	Size        int64  `json:"size,omitempty"`
	Bound       int64  `json:"bound,omitempty"`
	Command     string `json:"command,omitempty"`
	Retry       bool   `json:"retry"`
	RetryReason string `json:"retry_reason,omitempty"`
	Kept        bool   `json:"kept,omitempty"`
}

// unpublished adds the branches of r Cloudfield has not published to out
// and git's errors to untrusted, since a commit hook can write them, and
// says so in words that end a summary; none when it has none.
func unpublished(r protocol.Run, out, untrusted map[string]any) string {
	if len(r.PublishRefusals) == 0 {
		return ""
	}
	rows, errs, retry, keptCheckout := make([]unpublishedBranch, 0, len(r.PublishRefusals)), map[string]string{}, false, false
	for _, p := range r.PublishRefusals {
		rows = append(rows, unpublishedBranch{Branch: p.Branch, Outcome: p.Outcome, Head: p.Head, Size: p.Size, Bound: p.Bound, Command: p.Command,
			Retry: p.Retry, RetryReason: p.RetryReason, Kept: p.Kept})
		if p.Error != "" {
			errs[p.Branch] = clip(p.Error, maxText)
		}
		retry, keptCheckout = retry || p.Retry, keptCheckout || p.Kept
	}
	out["publish_refusals"] = rows
	if len(errs) > 0 {
		untrusted["publish_errors"] = errs
	}
	summary := fmt.Sprintf(" Cloudfield has not published %d of its branches (publish_refusals)", len(rows))
	if retry {
		summary += "; a person can publish them again with Publish again on its page"
	}
	if keptCheckout {
		summary += "; Cloudfield keeps the checkout that holds that work, which resuming the session takes up and Discard on its page deletes"
	}
	return summary + "."
}

func getRun(ctx context.Context, c calls, in getRunInput) (string, any, error) {
	var got protocol.RunResult
	if err := c.read(ctx, protocol.MethodRunGet, protocol.RunIDParams{RunID: in.RunID}, &got); err != nil {
		return "", nil, err
	}
	r := got.Run
	if in.IdempotencyKey != "" {
		return messageStatus(ctx, c, r, in.IdempotencyKey)
	}
	l, err := dashboardLinks(ctx, c.read)
	if err != nil {
		return "", nil, err
	}
	book, err := accounts(ctx, c.read)
	if err != nil {
		return "", nil, err
	}
	items, err := attention(ctx, c.read, r.WorkspaceID)
	if err != nil {
		return "", nil, err
	}
	reps, err := reports(ctx, c.read, r.WorkspaceID, r.ID)
	if err != nil {
		return "", nil, err
	}
	people, err := memberNames(ctx, c)
	if err != nil {
		return "", nil, err
	}
	row := rowOf(r, l, nil)
	row.name(people)
	untrusted := map[string]any{"run": row.Untrusted, "task": clip(r.Task, maxText)}
	if r.ModelError != "" {
		untrusted["model_error"] = clip(r.ModelError, maxReport)
	}
	row.Untrusted = nil
	receipt := runReceipt(r, l, book)
	out := map[string]any{"run": row, "launch": receipt, "branch": r.Branch,
		"paused": r.Paused, "pending_inputs": len(r.PendingInputs), "finished_at": r.FinishedAt, "review": r.Review, "untrusted": untrusted}
	summary := fmt.Sprintf("Session %s is %s on %s.", r.ID, r.Status, accountName(receipt))
	if r.AsleepSince != nil {
		out["asleep_since"] = *r.AsleepSince
		summary += " It is asleep since " + *r.AsleepSince + "."
		if r.WakingSince != nil {
			out["waking_since"] = *r.WakingSince
			summary += " Cloudfield has been waking it since " + *r.WakingSince + "."
		}
	}
	if sb := r.Sandbox; sb != nil && (sb.State == protocol.SandboxNone || sb.State == protocol.SandboxStarting || sb.State == protocol.SandboxEnding || sb.State == protocol.SandboxReleasing) {
		out["sandbox"] = map[string]any{"state": sb.State, "step": sb.Step, "released_at": sb.ReleasedAt, "released_for": sb.ReleasedFor}
		switch {
		case sb.State == protocol.SandboxStarting:
			summary += fmt.Sprintf(" Its sandbox is starting (%s).", sb.Step)
		case sb.State == protocol.SandboxEnding:
			summary += fmt.Sprintf(" Cloudfield is saving its work and removing its sandbox (%s).", sb.Step)
		case sb.State == protocol.SandboxReleasing && sb.ReleasedFor == protocol.ReleasedForDisk:
			summary += fmt.Sprintf(" Cloudfield is saving its work and removing its sandbox at its disk limit (%s); the session stays open, messages wait, and none starts until a person resumes it, as aether_resume_session does.", sb.Step)
		case sb.State == protocol.SandboxReleasing:
			summary += fmt.Sprintf(" Cloudfield is saving its work and removing its sandbox (%s); the session stays open, and aether_resume_session or a message starts a new sandbox.", sb.Step)
		case sb.ReleasedFor == protocol.ReleasedForDisk:
			untrusted["sandbox_error"] = clip(sb.Error, maxReport)
			summary += " It has no sandbox: Cloudfield saved its work and removed it at its disk limit (untrusted.sandbox_error); messages wait, and none starts until a person resumes it, as aether_resume_session does."
		case sb.Error != "":
			untrusted["sandbox_error"] = clip(sb.Error, maxReport)
			summary += " It has no sandbox: the last start failed (untrusted.sandbox_error), and none starts until a person resumes it, as aether_resume_session does."
		default:
			summary += " It has no sandbox; aether_resume_session starts one."
		}
	}
	if sb := r.Sandbox; sb != nil && sb.Disk != nil {
		d := sb.Disk
		out["disk"] = d
		summary += " Its sandbox takes " + protocol.DiskSize(d.Bytes) + " of disk"
		switch {
		case d.LimitBytes == 0:
		case d.AllowanceBytes > 0:
			summary += fmt.Sprintf(", over its %s limit: it started over it, so Cloudfield saves its work and removes the sandbox only if it grows past %s", protocol.DiskSize(d.LimitBytes), protocol.DiskSize(d.AllowanceBytes))
		case d.Bytes >= d.LimitBytes && sb.State != protocol.SandboxEnding && sb.State != protocol.SandboxReleasing:
			summary += fmt.Sprintf(", over its %s limit: Cloudfield saves its work and removes the sandbox when the session next sleeps or once it grows", protocol.DiskSize(d.LimitBytes))
		default:
			summary += fmt.Sprintf(", of a %s limit at which Cloudfield saves its work and removes the sandbox", protocol.DiskSize(d.LimitBytes))
		}
		summary += "."
	}
	if len(r.WaitConditions) > 0 {
		waits := make([]protocol.WaitCondition, len(r.WaitConditions))
		var texts []waitText
		for i, w := range r.WaitConditions {
			if w.Summary != "" || w.Detail != "" || w.LastError != "" || w.LastDeliveryError != "" {
				texts = append(texts, waitText{ID: w.ID, Summary: clip(w.Summary, maxReport), Detail: clip(w.Detail, maxReport),
					LastError: clip(w.LastError, maxReport), LastDeliveryError: clip(w.LastDeliveryError, maxReport)})
			}
			w.Summary, w.Detail, w.LastError, w.LastDeliveryError = "", "", "", ""
			waits[i] = w
		}
		out["wait_conditions"] = waits
		if len(texts) > 0 {
			untrusted["wait_conditions"] = texts
		}
	}
	if len(row.WaitingUntil) > 0 {
		summary += " Waiting until " + strings.Join(row.WaitingUntil, " or ") + "."
	}
	if row.Waiting != "" {
		summary += " " + row.Waiting + "."
	}
	switch {
	case r.ConversationError == "":
	case r.Mode == string(domain.LaunchTUI):
		untrusted["conversation_error"] = clip(r.ConversationError, maxReport)
		choice := "Start a new conversation"
		if r.ConversationResumable {
			choice = "Resume or " + choice
		}
		summary += " Its agent is not running and its terminal runs a shell (untrusted.conversation_error), so a message waits until the agent starts: a person chooses " + choice + " on its page."
	default:
		untrusted["conversation_error"] = clip(r.ConversationError, maxReport)
		summary += " Its agent did not restore its conversation (untrusted.conversation_error), so none is open and a message waits until one opens: a person chooses Retry or Start a new conversation on its page."
	}
	var questions []attentionRow
	for _, it := range items {
		if it.RunID == r.ID && it.Kind == protocol.AttentionKindAsk {
			questions = append(questions, attentionRowOf(it, l, c.surface, c.actions))
			continue
		}
		if it.RunID == r.ID {
			if it.Kind != protocol.AttentionKindReady {
				row := attentionRowOf(it, l, c.surface, c.actions)
				if it.Request == nil && it.Message == nil && len(reps) > 0 && reportCut(row.Untrusted.Reason, reps[0].Summary) {
					row.Cut = wholeIn
				}
				out["needs_you"] = row
			}
			summary += " " + attentionLabel(it) + "."
		}
	}
	if len(questions) > 0 {
		out["questions"] = questions
		summary += fmt.Sprintf(" It asks its owner %d question(s): answer each as its answer_with says, by its answer_id.", len(questions))
	}
	if len(reps) > 0 {
		untrusted["latest_report"] = reps[0]
	}
	summary += unpublished(r, out, untrusted)
	// The built-in assistant's calls have no deadline to keep.
	slow := c.read
	if c.surface.budget() > 0 {
		slow = limited(c.read, slowLimit)
	}
	var pr protocol.RunPRStatusResult
	if err := slow(ctx, protocol.MethodRunPRStatus, protocol.RunPRStatusParams{RunID: r.ID}, &pr); err != nil {
		pr.Error = err.Error()
	}
	if pr.PullRequest != nil {
		out["pr"] = prOf(pr.PullRequest)
		untrusted["pr_title"] = clip(pr.PullRequest.Title, maxReport)
	}
	if pr.Error != "" {
		out["pr_error"] = pr.Error
	}
	if r.ParentRunID != "" {
		out["parent_run_id"], out["parent_url"] = r.ParentRunID, l.run(r.ParentRunID)
	}
	addChildren(ctx, slow, l, book, r.ID, out, untrusted)
	if in.Evidence {
		unconfirmed := addRunEvidence(ctx, slow, r, got.PullRequests, reps, &pr, out)
		if cs := out["evidence"].(map[string]any)["conflicts"].([]string); len(cs) > 0 {
			summary += " Its report conflicts with the evidence: " + strings.Join(cs, ", ") + "."
		}
		summary += unconfirmed
	}
	return summary, out, nil
}

// childRow is a child run of a run, at depth 1 for its own children.
type childRow struct {
	RunID string `json:"run_id"`
	State string `json:"state"`
	// Waiting is the capacity refusal a queued subsession waits on.
	Waiting string `json:"waiting,omitempty"`
	choice
	Report map[string]string `json:"report,omitempty"`
	URL    string            `json:"url,omitempty"`
}

// addChildren adds run id's descendants, nearest first, to out, and what
// their parents asked of them to untrusted; a failed read is part of the
// result.
func addChildren(ctx context.Context, read Call, l links, book accountBook, id string, out, untrusted map[string]any) {
	var res protocol.RunChildrenResult
	if err := read(ctx, protocol.MethodRunChildren, protocol.RunChildrenParams{RunID: id}, &res); err != nil {
		if !noChildRuns(err) {
			out["children_error"] = err.Error()
		}
		return
	}
	if len(res.Children) == 0 {
		return
	}
	rows, purposes, summaries := []childRow{}, map[string]string{}, map[string]string{}
	for _, ch := range res.Children[:min(len(res.Children), defaultRows)] {
		row := childRow{RunID: ch.RunID, State: ch.State, choice: choiceOf(ch.Harness, ch.Mode, ch.Model, ch.AccountMemberID, book),
			URL: l.run(ch.RunID)}
		if ch.State == protocol.ChildQueued || ch.State == protocol.ChildStarting {
			row.Waiting = ch.Error
		}
		if ch.Report != nil {
			row.Report = map[string]string{"outcome": ch.Report.Outcome, "at": ch.Report.At}
			summaries[ch.RunID] = clip(ch.Report.Summary, maxReport)
		}
		rows = append(rows, row)
		purposes[ch.RunID] = clip(ch.Purpose, maxReport)
	}
	out["children"], untrusted["child_purposes"] = rows, purposes
	if len(summaries) > 0 {
		untrusted["child_reports"] = summaries
	}
	if len(res.Children) > len(rows) {
		out["children_total"] = len(res.Children)
	}
}

// noChildRuns reports whether err is from a server without child runs,
// which has none to list.
// noChildRuns reports a server without child runs, which has none to list;
// any other failure, such as a lost connection, is reported.
func noChildRuns(err error) bool {
	var perr *protocol.Error
	var data struct {
		Reason string `json:"reason"`
	}
	return errors.As(err, &perr) && (perr.Code == protocol.CodeMethodNotFound ||
		perr.Code == protocol.CodeUnavailable && json.Unmarshal(perr.Data, &data) == nil && data.Reason == protocol.ErrorReasonChildrenUnavailable)
}

// periodRange is [from, to) for today, yesterday or the last seven days
// in zone, ending tomorrow at midnight.
func periodRange(period, zone string, now time.Time) (time.Time, time.Time, error) {
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "Local" {
		return time.Time{}, time.Time{}, invalid("time_zone %q is not an IANA time zone such as Europe/Berlin", zone)
	}
	now = now.In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	switch period {
	case "yesterday":
		return today.AddDate(0, 0, -1), today, nil
	case "week":
		return today.AddDate(0, 0, -6), today.AddDate(0, 0, 1), nil
	}
	return today, today.AddDate(0, 0, 1), nil
}

func activitySummary(ctx context.Context, c calls, in activityInput) (string, any, error) {
	from, to, err := periodRange(in.Period, in.TimeZone, time.Now())
	if err != nil {
		return "", nil, err
	}
	l, err := dashboardLinks(ctx, c.read)
	if err != nil {
		return "", nil, err
	}
	var res protocol.InsightsResult
	if err := c.read(ctx, protocol.MethodInsightsGet, protocol.InsightsParams{WorkspaceID: in.WorkspaceID, Scope: protocol.InsightsScopeMine,
		From: from.Format(time.RFC3339), To: to.Format(time.RFC3339), TimeZone: in.TimeZone}, &res); err != nil {
		return "", nil, err
	}
	type finished struct {
		RunID   string `json:"run_id"`
		Status  string `json:"status"`
		PRURL   string `json:"pr_url,omitempty"`
		PRState string `json:"pr_state,omitempty"`
		URL     string `json:"url,omitempty"`
	}
	type finishedText struct {
		RunID  string `json:"run_id"`
		Title  string `json:"title,omitempty"`
		Reason string `json:"reason,omitempty"`
	}
	recent, texts := []finished{}, []finishedText{}
	inRecent := map[string]bool{}
	workspaces := []string{}
	for _, r := range res.Recent[:min(len(res.Recent), defaultRows)] {
		recent = append(recent, finished{RunID: r.RunID, Status: r.Status, PRURL: r.PRURL, PRState: r.PRState, URL: l.run(r.RunID)})
		texts = append(texts, finishedText{RunID: r.RunID, Title: clip(r.Title, maxReport), Reason: clip(r.Reason, maxReport)})
		inRecent[r.RunID] = true
		if !slices.Contains(workspaces, r.WorkspaceID) {
			workspaces = append(workspaces, r.WorkspaceID)
		}
	}
	latest := []report{}
	seen := map[string]bool{}
	for _, ws := range workspaces {
		reps, err := reports(ctx, c.read, ws, "")
		if err != nil {
			return "", nil, err
		}
		for _, rep := range reps {
			if inRecent[rep.RunID] && !seen[rep.RunID] {
				seen[rep.RunID] = true
				latest = append(latest, rep)
			}
		}
	}
	t := res.Totals
	out := map[string]any{"from": res.From, "to": res.To, "time_zone": res.TimeZone,
		"totals":        map[string]int{"launched": t.Launched, "completed": t.Completed, "merged": t.Merged, "failed": t.Failed, "active": t.Active},
		"pull_requests": res.PullRequests,
		"needs_you":     res.NeedsYou, "finished_runs": recent, "untrusted": map[string]any{"finished_runs": texts, "reports": latest}}
	return fmt.Sprintf("%d launched, %d completed, %d merged, %d failed, %d active; %d pull requests merged.",
		t.Launched, t.Completed, t.Merged, t.Failed, t.Active, res.PullRequests.Merged), out, nil
}

const (
	diffPageFiles = 10
	diffFileText  = 6000
	diffPageText  = 12000
)

func runChanges(ctx context.Context, c calls, in changesInput) (string, any, error) {
	r, err := getRunRecord(ctx, c.read, in.RunID)
	if err != nil {
		return "", nil, err
	}
	if in.CommitsOffset < 0 || in.CommitsOffset >= protocol.MaxRunGitLogLimit {
		return "", nil, invalid("commits_offset must be between 0 and %d", protocol.MaxRunGitLogLimit-1)
	}
	out := map[string]any{"run_id": r.ID, "branch": r.Branch}
	if in.Repo != "" {
		out["repo"] = in.Repo
	}
	if len(r.Repos) > 1 {
		type repo struct {
			WorkspaceID string `json:"workspace_id"`
			Name        string `json:"name"`
			Branch      string `json:"branch"`
			Primary     bool   `json:"primary,omitempty"`
		}
		repos := make([]repo, 0, len(r.Repos))
		for _, rp := range r.Repos {
			repos = append(repos, repo{rp.WorkspaceID, rp.Name, rp.Branch, rp.Primary})
		}
		out["repos"] = repos
	}
	untrusted := map[string]any{}
	summary := fmt.Sprintf("Session %s:", r.ID)
	var log protocol.RunGitLogResult
	limit := min(in.CommitsOffset+defaultRows, protocol.MaxRunGitLogLimit)
	switch err := c.read(ctx, protocol.MethodRunGitLog, protocol.RunGitLogParams{RunID: r.ID, Repo: in.Repo, Limit: limit}, &log); {
	case err != nil:
		out["git_error"] = err.Error()
	case log.Error != "":
		out["git_error"] = log.Error
	default:
		type commit struct {
			Short   string `json:"short"`
			Subject string `json:"subject"`
			Author  string `json:"author"`
			At      string `json:"at"`
		}
		page := log.Commits[min(in.CommitsOffset, len(log.Commits)):]
		commits := make([]commit, 0, len(page))
		for _, cm := range page {
			commits = append(commits, commit{Short: cm.Short, Subject: clip(cm.Subject, maxReport), Author: cm.Author, At: cm.AuthoredAt})
		}
		if next := in.CommitsOffset + len(commits); len(log.Commits) == limit && next < min(log.Ahead, protocol.MaxRunGitLogLimit) {
			out["next_commits_offset"] = next
		}
		conflicts := make([]string, 0, len(log.Conflicts))
		for _, cf := range log.Conflicts {
			conflicts = append(conflicts, cf.Path)
		}
		out["branch"], out["base_ref"], out["ahead"], out["behind"], out["conflicts"] = cmp.Or(log.Branch, r.Branch), log.BaseRef, log.Ahead, log.Behind, conflicts
		if log.ConflictsError != "" {
			out["conflicts_error"] = log.ConflictsError
		}
		untrusted["commits"] = commits
		summary += fmt.Sprintf(" %d commits ahead, %d behind, %d predicted conflicts.", log.Ahead, log.Behind, len(conflicts))
	}
	if in.Repo == "" {
		var ev protocol.EvidencePacketListResult
		switch err := c.read(ctx, protocol.MethodRunEvidenceList, protocol.RunEvidenceListParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, Limit: 1}, &ev); {
		case err != nil:
			out["evidence_error"] = err.Error()
		case len(ev.Packets) > 0:
			p := ev.Packets[0]
			out["changed_files"] = p.ChangedFiles
			untrusted["evidence"] = map[string]any{"captured_at": p.CapturedAt, "verification_notes": clip(p.VerificationNotes, maxText),
				"unresolved": p.UnresolvedFacts, "next_action": clip(p.NextAction, maxText)}
			summary += fmt.Sprintf(" %d changed files in its latest evidence.", len(p.ChangedFiles))
		}
	}
	if in.IncludeDiff {
		var diff protocol.RunGitDiffResult
		switch err := c.read(ctx, protocol.MethodRunGitDiff, protocol.RunGitDiffParams{RunID: r.ID, Repo: in.Repo, Base: true}, &diff); {
		case err != nil:
			out["diff_error"] = err.Error()
		case diff.Error != "":
			out["diff_error"] = diff.Error
		default:
			// An unresolved conflict's file starts with a combined-diff
			// header instead of diff --git.
			var files []string
			var file strings.Builder
			for line := range strings.Lines(diff.Output.Stdout) {
				if file.Len() > 0 && (strings.HasPrefix(line, "diff --git ") || strings.HasPrefix(line, "diff --cc ") || strings.HasPrefix(line, "diff --combined ")) {
					files = append(files, strings.TrimSuffix(file.String(), "\n"))
					file.Reset()
				}
				file.WriteString(line)
			}
			if file.Len() > 0 {
				files = append(files, strings.TrimSuffix(file.String(), "\n"))
			}
			if in.DiffFile < 0 || (in.DiffFile > 0 && in.DiffFile >= len(files)) {
				return "", nil, invalid("diff_file %d is past the diff's %d files", in.DiffFile, len(files))
			}
			var page []string
			var clipped []int
			size := 0
			for i, f := range files[in.DiffFile:] {
				cut := len(f) > diffFileText
				if cut {
					n := diffFileText - len("…")
					for !utf8.RuneStart(f[n]) {
						n--
					}
					f = f[:n] + "…"
				}
				if len(page) == diffPageFiles || size+len(f) > diffPageText {
					break
				}
				if cut {
					clipped = append(clipped, in.DiffFile+i)
				}
				page, size = append(page, f), size+len(f)
			}
			out["diff_files"] = len(files)
			if len(clipped) > 0 {
				out["diff_clipped_files"] = clipped
			}
			if diff.Output.Truncated {
				// The server cuts the diff before paging sees it.
				out["diff_truncated"] = true
			}
			if next := in.DiffFile + len(page); next < len(files) {
				out["next_diff_file"] = next
			}
			if page == nil {
				page = []string{}
				out["diff_note"] = "tracked files in the worktree match the merge base with " + cmp.Or(diff.BaseRef, "the session's base") + "; untracked files are not in a diff"
				if diff.Output.Truncated {
					out["diff_note"] = "the server cut the diff output before any file; the diff is not known to be empty"
				}
			}
			untrusted["diff"] = page
		}
	}
	out["untrusted"] = untrusted
	return summary, out, nil
}

type prStatusInput struct {
	RunID string `json:"run_id"`
	Repo  string `json:"repo,omitempty" jsonschema:"a run_changes repos[].workspace_id"`
}

func prStatus(ctx context.Context, c calls, in prStatusInput) (string, any, error) {
	var res protocol.RunPRFeedbackResult
	if err := c.read(ctx, protocol.MethodRunPRFeedback, protocol.RunPRFeedbackParams{RunID: in.RunID, Repo: in.Repo, Limit: 30}, &res); err != nil {
		return "", nil, err
	}
	if res.PullRequest == nil {
		msg := cmp.Or(res.Error, "session "+in.RunID+" has no pull request")
		return "", nil, &protocol.Error{Code: protocol.CodeNotFound, Message: msg + "; aether_message_session can ask its agent to open one"}
	}
	type check struct {
		Name       string `json:"name"`
		Conclusion string `json:"conclusion"`
		URL        string `json:"url,omitempty"`
	}
	var passed, pending int
	failing := []check{}
	for _, ch := range res.Checks {
		switch strings.ToUpper(ch.Conclusion) {
		case "SUCCESS", "NEUTRAL", "SKIPPED":
			passed++
		case "":
			pending++
		default:
			failing = append(failing, check{Name: clip(ch.Name, maxReport), Conclusion: ch.Conclusion, URL: ch.URL})
		}
	}
	type review struct {
		Author string `json:"author"`
		State  string `json:"state"`
		Body   string `json:"body,omitempty"`
	}
	type comment struct {
		Author string `json:"author"`
		Path   string `json:"path,omitempty"`
		Line   *int   `json:"line,omitempty"`
		Body   string `json:"body"`
		URL    string `json:"url"`
	}
	reviews := make([]review, 0, len(res.Reviews))
	for _, rv := range res.Reviews {
		reviews = append(reviews, review{Author: rv.Author, State: rv.State, Body: clip(rv.Body, maxFeedback)})
	}
	comments := make([]comment, 0, len(res.Comments)+len(res.ReviewComments))
	for _, cm := range res.Comments {
		comments = append(comments, comment{Author: cm.Author, Body: clip(cm.Body, maxFeedback), URL: cm.URL})
	}
	for _, cm := range res.ReviewComments {
		comments = append(comments, comment{Author: cm.Author, Path: cm.Path, Line: cm.Line, Body: clip(cm.Body, maxFeedback), URL: cm.URL})
	}
	pr := prOf(res.PullRequest)
	out := map[string]any{"run_id": in.RunID, "pr": pr, "mergeable": res.Mergeable, "merge_state": res.MergeStateStatus,
		"checks":    map[string]int{"passed": passed, "pending": pending, "failing": len(failing)},
		"untrusted": map[string]any{"title": clip(res.PullRequest.Title, maxReport), "failing_checks": failing, "reviews": reviews, "comments": comments}}
	if res.Error != "" {
		out["error"] = res.Error
	}
	counted := ""
	if res.Truncated {
		out["truncated"] = true
		counted = " (truncated: at least these many)"
	}
	commented := fmt.Sprintf("%d comments", len(comments))
	if res.CommentsUnavailable {
		out["comments_unavailable"] = true
		commented = "comments unavailable (the session's environment is gone)"
	}
	reviewed := fmt.Sprintf("%d reviews", len(reviews))
	if res.ReviewsUnavailable {
		out["reviews_unavailable"] = true
		reviewed = "reviews unavailable (" + res.Error + ")"
	}
	return fmt.Sprintf("PR #%d is %s: %d checks passed, %d failing, %d pending; %s, %s%s; merge state %s.",
		pr.Number, pr.State, passed, len(failing), pending, reviewed, commented, counted, cmp.Or(res.MergeStateStatus, "unknown")), out, nil
}

func overlaps(ctx context.Context, c calls, in overlapsInput) (string, any, error) {
	var res protocol.RunOverlapsResult
	if err := c.read(ctx, protocol.MethodRunOverlaps, nil, &res); err != nil {
		return "", nil, err
	}
	l, err := dashboardLinks(ctx, c.read)
	if err != nil {
		return "", nil, err
	}
	names, err := workspaceNames(ctx, c.read)
	if err != nil {
		return "", nil, err
	}
	params := struct {
		protocol.RunListParams
		Mine bool `json:"mine"`
	}{protocol.RunListParams{ActiveOnly: true}, false}
	var active protocol.RunListResult
	if err := c.read(ctx, protocol.MethodRunList, params, &active); err != nil {
		return "", nil, err
	}
	runs := map[string]protocol.Run{}
	for _, r := range active.Runs {
		runs[r.ID] = r
	}
	type side struct {
		RunID     string `json:"run_id"`
		Workspace string `json:"workspace,omitempty"`
		URL       string `json:"url,omitempty"`
	}
	type pair struct {
		Runs      [2]side  `json:"runs"`
		Files     []string `json:"files"`
		FileCount int      `json:"file_count"`
		Untrusted struct {
			Titles [2]string `json:"titles"`
		} `json:"untrusted"`
	}
	sideOf := func(id string) side {
		return side{RunID: id, Workspace: names[runs[id].WorkspaceID], URL: l.run(id)}
	}
	// run.overlaps reports every pair from both sides; the pair is kept
	// from the side whose run id sorts first.
	pairs := []pair{}
	for _, o := range res.Overlaps {
		for _, p := range o.With {
			if o.RunID > p.RunID || (in.RunID != "" && in.RunID != o.RunID && in.RunID != p.RunID) {
				continue
			}
			row := pair{Runs: [2]side{sideOf(o.RunID), sideOf(p.RunID)}, Files: p.Files, FileCount: p.FileCount}
			row.Untrusted.Titles = [2]string{runTitle(runs[o.RunID]), runTitle(runs[p.RunID])}
			pairs = append(pairs, row)
		}
	}
	return fmt.Sprintf("%d overlapping pairs of active sessions.", len(pairs)), map[string]any{"pairs": pairs}, nil
}

func memorySearch(ctx context.Context, c calls, in memoryInput) (string, any, error) {
	if in.ID != "" {
		var res protocol.MemoryShowResult
		if err := c.read(ctx, protocol.MethodMemoryShow, protocol.MemoryShowParams{WorkspaceID: in.WorkspaceID, ID: in.ID}, &res); err != nil {
			return "", nil, err
		}
		chain := make([]note, 0, min(len(res.Chain), defaultRows))
		for _, m := range res.Chain[:min(len(res.Chain), defaultRows)] {
			chain = append(chain, noteOf(m, maxText))
		}
		return fmt.Sprintf("Note %s (%s), %d other notes in its replacement chain.", res.Item.ID, res.Item.Kind, len(res.Chain)),
			map[string]any{"id": res.Item.ID, "untrusted": map[string]any{"note": noteOf(res.Item, 4000), "chain": chain}}, nil
	}
	var res protocol.MemorySearchResult
	if err := c.read(ctx, protocol.MethodMemorySearch, protocol.MemorySearchParams{WorkspaceID: in.WorkspaceID, Words: in.Words, Kind: in.Kind, File: in.File, All: in.All}, &res); err != nil {
		return "", nil, err
	}
	notes := make([]note, 0, len(res.Items))
	for _, m := range res.Items {
		notes = append(notes, noteOf(m, maxText))
	}
	return fmt.Sprintf("%d notes.", len(notes)), map[string]any{"untrusted": map[string]any{"notes": notes}}, nil
}
