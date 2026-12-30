package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/cloudfield-ai/cloudfield/internal/attribution"
	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
)

func init() {
	register(command{
		name:  "sessions",
		short: "list open sessions and the newest finished ones, each with its SANDBOX: awake, asleep, none, starting, ending or releasing, and its size once measured (--needs-you: sessions that need a member; --archived: only archived; --all: every finished one), or show one: cloudfield sessions <session-id>",
		usage: "cloudfield sessions [--needs-you|--archived] [--all] [--json]\n" +
			"cloudfield sessions <session-id> [--json]",
		example: "cloudfield sessions --json\n" +
			"cloudfield sessions --needs-you\n" +
			"cloudfield sessions run-d6ay38tj8j --json",
		flags: true,
		run:   runRuns,
	})
}

func runNotFound(runID string, err error) error {
	var perr *protocol.Error
	if errors.As(err, &perr) && perr.Code == protocol.CodeNotFound {
		return fmt.Errorf(named("session %s not found; cloudfield sessions lists sessions"), runID)
	}
	return err
}

func getRun(c *protocol.Client, runID string) (protocol.Run, error) {
	var res protocol.RunResult
	if err := c.Call(protocol.MethodRunGet, protocol.RunIDParams{RunID: runID}, &res); err != nil {
		return protocol.Run{}, runNotFound(runID, err)
	}
	return res.Run, nil
}

type runView struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	Workspace   string `json:"workspace"`
	Status      string `json:"status"`
	State       string `json:"state"`
	Reason      string `json:"reason,omitempty"`
	// Warning is what an Enhanced session could not record for you to see.
	Warning string `json:"warning,omitempty"`
	// Stalled names the rule a stalled session is held by; NeedsYouSince
	// is when the oldest request it waits on a person for opened.
	Stalled       string  `json:"stalled,omitempty"`
	NeedsYouSince *string `json:"needs_you_since,omitempty"`
	// Wait is the evidence behind a reported wait; WaitText is its line.
	Wait          *domain.RunWait `json:"wait,omitempty"`
	WaitText      string          `json:"wait_text,omitempty"`
	PendingInputs []pendingInput  `json:"pending_inputs"`
	// Questions are listed on the session itself, apart from agent inputs.
	Questions []*protocol.AttentionQuestion `json:"questions,omitempty"`
	Optional  []*protocol.AttentionQuestion `json:"optional,omitempty"`
	// PermissionPrompts says how the agent's permission requests are
	// answered when a choice covers the session; empty while it asks by
	// default.
	PermissionPrompts string             `json:"permission_prompts,omitempty"`
	Branch            string             `json:"branch"`
	WorkingBranch     string             `json:"working_branch,omitempty"`
	StartPR           *protocol.BranchPR `json:"start_pr,omitempty"`
	Report            *runReport         `json:"report,omitempty"`
	// AsleepSince is when idleness stopped the session's container or
	// saved its VM; AsleepSaved while the VM keeps every process, and
	// AsleepInMemory while it keeps them paused in memory, not on disk.
	AsleepSince    *string `json:"asleep_since,omitempty"`
	AsleepSaved    bool    `json:"asleep_saved,omitempty"`
	AsleepInMemory bool    `json:"asleep_in_memory,omitempty"`
	WakeError      string  `json:"wake_error,omitempty"`
	// WakeErrorSince is when the wakes that failed without a break began.
	WakeErrorSince *string `json:"wake_error_since,omitempty"`
	// ConversationError is why the session has no conversation open: an
	// Enhanced agent did not restore it, or a Standard session's agent is
	// not running. ConversationResumable says cloudfield resume starts that
	// Standard agent on the conversation the session records.
	ConversationError     string `json:"conversation_error,omitempty"`
	ConversationResumable bool   `json:"conversation_resumable,omitempty"`
	// Agent and Mode are the values --agent and --mode take, not the wire's
	// harness and mode.
	Agent              string                   `json:"agent"`
	Mode               string                   `json:"mode"`
	Model              string                   `json:"model,omitempty"`
	Effort             string                   `json:"effort,omitempty"`
	ParentRunID        string                   `json:"parent_run_id,omitempty"`
	RootRunID          string                   `json:"root_run_id,omitempty"`
	ChildPurpose       string                   `json:"child_purpose,omitempty"`
	Detached           bool                     `json:"detached,omitempty"`
	Children           string                   `json:"children,omitempty"`
	UnackedMessages    int                      `json:"unacked_messages"`
	OldestUnackedAt    *string                  `json:"oldest_unacked_at,omitempty"`
	WaitConditions     []protocol.WaitCondition `json:"wait_conditions,omitempty"`
	ControllerMemberID string                   `json:"controller_member_id,omitempty"`
	// AccountLogin is the added login the session spends; empty on the
	// default login, and AccountLoginName empty once the login is removed.
	AccountLogin       string `json:"account_login,omitempty"`
	AccountLoginName   string `json:"account_login_name,omitempty"`
	AccountLoginPerUse bool   `json:"account_login_per_use,omitempty"`
	// PublishRefusals are the branches of the ended session Cloudfield has
	// not published, as run.get gives them.
	PublishRefusals  []protocol.PublishRefusal `json:"publish_refusals,omitempty"`
	Machine          *protocol.RunMachine      `json:"machine,omitempty"`
	Sandbox          *protocol.RunSandbox      `json:"sandbox,omitempty"`
	LastInterruption *protocol.Interruption    `json:"last_interruption,omitempty"`
	ConsoleCommand   string                    `json:"console_command,omitempty"`
}

// pendingInput.Options are those cloudfield answer accepts; a standard run's
// request is answered in its terminal and has none.
type pendingInput struct {
	Kind      string                     `json:"kind"`
	RequestID string                     `json:"request_id"`
	Options   []protocol.AttentionOption `json:"options,omitempty"`
}

type runReport struct {
	Outcome string `json:"outcome"`
	Summary string `json:"summary"`
}

func viewOf(r protocol.Run, workspace string, items []protocol.AttentionItem, reports map[string]runReport) runView {
	v := runView{
		ID: r.ID, WorkspaceID: r.WorkspaceID, Workspace: workspace, Status: displayStatus(r), State: r.Status,
		Reason: r.Reason, Warning: r.Warning, Stalled: r.Stalled, NeedsYouSince: r.NeedsYouSince, Wait: r.Wait, WaitText: r.Wait.Text(time.Now()), Branch: r.Branch, PendingInputs: []pendingInput{},
		PermissionPrompts: promptsLine(r),
		WorkingBranch:     r.WorkingBranch,
		StartPR:           r.StartPR,
		AsleepSince:       r.AsleepSince, AsleepSaved: r.AsleepSaved, AsleepInMemory: r.AsleepInMemory, WakeError: r.WakeError, WakeErrorSince: r.WakeErrorSince,
		ConversationError: r.ConversationError, ConversationResumable: r.ConversationResumable, Agent: r.Harness, Mode: modeName(r.Mode), Model: r.Model, Effort: r.Effort,
		ParentRunID: r.ParentRunID, RootRunID: r.RootRunID, ChildPurpose: r.ChildPurpose, Detached: r.Detached, Children: r.Children,
		UnackedMessages: r.UnackedMessages, OldestUnackedAt: r.OldestUnackedAt,
		WaitConditions: r.WaitConditions, ControllerMemberID: r.ControllerMemberID,
		AccountLogin: r.AccountLogin, AccountLoginName: r.AccountLoginName, AccountLoginPerUse: r.AccountLoginPerUse,
		PublishRefusals: r.PublishRefusals, Machine: r.Machine, Sandbox: r.Sandbox, LastInterruption: r.LastInterruption,
	}
	if r.LastInterruption != nil && r.LastInterruption.ConsoleUntil != "" {
		v.ConsoleCommand = fmt.Sprintf(named("cloudfield logs %s --console"), shellquote.Quote(printable(r.ID)))
	}
	offered := map[string][]protocol.AttentionOption{}
	for _, it := range items {
		if it.RunID == r.ID && it.Request != nil {
			offered[it.Request.ID] = answerOptions(it)
		}
	}
	for _, in := range r.PendingInputs {
		v.PendingInputs = append(v.PendingInputs, pendingInput{Kind: in.Kind, RequestID: in.ID, Options: offered[in.ID]})
	}
	if rep, ok := reports[r.ID]; ok {
		v.Report = &rep
	}
	return v
}

// One page of the run's newest timeline entries: a report older than that
// page is not shown.
func latestReport(c *protocol.Client, workspaceID, runID string) (runReport, bool, error) {
	params := protocol.WorkspaceTimelineParams{WorkspaceID: workspaceID, RunID: runID, Types: []string{string(events.TypeTimeline)}, Newest: true, Limit: timelinePageSize}
	var res protocol.WorkspaceTimelineResult
	if err := c.Call(protocol.MethodWorkspaceTimeline, params, &res); err != nil {
		return runReport{}, false, err
	}
	for _, ev := range slices.Backward(res.Events) {
		p, err := events.DecodePayload(events.Type(ev.Type), ev.Payload)
		if entry, ok := p.(events.TimelinePayload); err == nil && ok && entry.Kind == events.TimelineReport {
			return runReport{Outcome: entry.Outcome, Summary: entry.Summary}, true, nil
		}
	}
	return runReport{}, false, nil
}

func attentionList(c *protocol.Client, workspaceID string) (protocol.AttentionListResult, error) {
	var res protocol.AttentionListResult
	if err := c.Call(protocol.MethodAttentionList, protocol.AttentionListParams{WorkspaceID: workspaceID}, &res); err != nil {
		return res, err
	}
	// Older servers included history and optional questions in Items.
	// Partition once for sessions and wait; answer looks up ids in all lists.
	res.Items = slices.DeleteFunc(res.Items, func(it protocol.AttentionItem) bool {
		switch it.Kind {
		case "ready", "ended", "checkout-kept":
			return true
		case protocol.AttentionKindNeedsInput:
			// A routine interruption used to suggest a reply, with any
			// warning inserted between the reason and the suggestion.
			reason, ok := strings.CutSuffix(it.Reason, " · reply to continue")
			return ok && (reason == "Turn interrupted" || strings.HasPrefix(reason, "Turn interrupted — "))
		case protocol.AttentionKindAsk:
			if q := it.Question; q != nil && (!q.Answers || protocol.OptionalQuestion(q.Source, q.Urgency, q.Default)) {
				res.Optional = append(res.Optional, it)
				return true
			}
		}
		return false
	})
	return res, nil
}

// Only Items can require a decision. An ask can arrive during a working
// turn, independently of the session's activity and of its native inputs.
type runAttention map[string][]protocol.AttentionItem

func indexAttention(items []protocol.AttentionItem) runAttention {
	byRun := make(runAttention)
	for i, it := range items {
		if it.RunID == "" {
			continue
		}
		if rows := byRun[it.RunID]; rows == nil {
			byRun[it.RunID] = items[i : i+1 : i+1]
		} else {
			byRun[it.RunID] = append(rows, it)
		}
	}
	return byRun
}

func (a runAttention) needs(r protocol.Run) bool {
	return !r.Paused && len(a[r.ID]) != 0 || sessionNeedsYou(r)
}

func workspaceNames(c *protocol.Client) (map[string]string, error) {
	var res protocol.WorkspaceListResult
	if err := c.Call(protocol.MethodWorkspaceList, struct{}{}, &res); err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, w := range res.Workspaces {
		names[w.ID] = w.Name
	}
	return names, nil
}

// items must be the attention items of r's workspace.
func runViewOf(c *protocol.Client, r protocol.Run, items []protocol.AttentionItem) (runView, error) {
	names, err := workspaceNames(c)
	if err != nil {
		return runView{}, err
	}
	reports, err := reportsOf(c, []protocol.Run{r})
	if err != nil {
		return runView{}, err
	}
	return viewOf(r, names[r.WorkspaceID], items, reports), nil
}

func reportsOf(c *protocol.Client, runs []protocol.Run) (map[string]runReport, error) {
	reports := map[string]runReport{}
	for _, r := range runs {
		if rep := r.LatestReport; rep != nil {
			if rep.Outcome != "" {
				reports[r.ID] = runReport{Outcome: rep.Outcome, Summary: rep.Summary}
			}
			continue
		}
		rep, ok, err := latestReport(c, r.WorkspaceID, r.ID)
		if err != nil {
			return nil, err
		}
		if ok {
			reports[r.ID] = rep
		}
	}
	return reports, nil
}

func listRunViews(c *protocol.Client, runs []protocol.Run, items runAttention) ([]runView, error) {
	names, err := workspaceNames(c)
	if err != nil {
		return nil, err
	}
	reports, err := reportsOf(c, runs)
	if err != nil {
		return nil, err
	}
	views := make([]runView, 0, len(runs))
	for _, r := range runs {
		views = append(views, viewOf(r, names[r.WorkspaceID], items[r.ID], reports))
	}
	return views, nil
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("write json: %w", err)
	}
	return nil
}

// shownReason is v's reason as printed. Where the status is Agent not
// running it is the conversation error: the reason repeats the status.
func shownReason(v runView) string {
	if v.Status == agentNotRunning {
		return v.ConversationError
	}
	return v.Reason
}

func statusLine(v runView) string {
	line := fmt.Sprintf("session %s %s", v.ID, v.Status)
	if reason := shownReason(v); reason != "" {
		line += ": " + printable(reason)
	}
	if v.Warning != "" {
		line += "\n  warning: " + printable(v.Warning)
	}
	if v.WaitText != "" {
		line += "\n  " + printable(v.WaitText)
	}
	return line
}

func printRunView(w io.Writer, v runView, controller string) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "run\t%s\n", v.ID)
	_, _ = fmt.Fprintf(tw, "status\t%s\n", v.Status)
	reason := shownReason(v)
	if reason != "" {
		_, _ = fmt.Fprintf(tw, "reason\t%s\n", printable(reason))
	}
	if last := v.LastInterruption; last != nil {
		line := printable(last.At)
		if !strings.Contains(reason, last.Reason) {
			line += ": " + printable(last.Reason)
		}
		_, _ = fmt.Fprintf(tw, "last interruption\t%s\n", line)
		if last.Evidence != "" {
			_, _ = fmt.Fprintf(tw, "evidence\t%s\n", printable(last.Evidence))
		}
		if v.ConsoleCommand != "" {
			_, _ = fmt.Fprintf(tw, "console\t%s  # until %s\n", v.ConsoleCommand, printable(last.ConsoleUntil))
		}
	}
	if v.Warning != "" {
		_, _ = fmt.Fprintf(tw, "warning\t%s\n", printable(v.Warning))
	}
	if v.WaitText != "" {
		_, _ = fmt.Fprintf(tw, "wait\t%s\n", printable(v.WaitText))
	}
	switch s := v.Sandbox; {
	case ending(s):
		_, _ = fmt.Fprintf(tw, "sandbox\t%s: %s\n", s.State, s.Step)
		if s.Error != "" {
			failed := "end failed"
			if s.State == protocol.SandboxReleasing {
				failed = "release failed"
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\ntries again\tfrom %s\n", failed, printable(s.Error), s.RetryAt)
		}
	case v.AsleepSince != nil:
		held := "its container is stopped"
		switch {
		case v.AsleepInMemory:
			held = "it is kept in memory with every process"
		case v.AsleepSaved:
			held = "it is saved to disk with every process"
		}
		_, _ = fmt.Fprintf(tw, "asleep\tsince %s; %s until %s\n", *v.AsleepSince, held, named("a message, opening its terminal (the dashboard's Terminal view, or cloudfield attach without --read-only), cloudfield ssh or cloudfield resume wakes it"))
	case s != nil:
		line := s.State
		if s.Step != "" {
			line += ": " + s.Step
		}
		if s.ReleasedAt != nil {
			line += " since " + *s.ReleasedAt
		}
		if s.State == protocol.SandboxNone {
			line += fmt.Sprintf(named("; cloudfield resume %s starts a new one"), v.ID)
		}
		_, _ = fmt.Fprintf(tw, "sandbox\t%s\n", line)
	}
	if s := v.Sandbox; s != nil && s.Error != "" && !ending(s) {
		_, _ = fmt.Fprintf(tw, "start failed\t%s\n", printable(s.Error))
	}
	if s := v.Sandbox; s != nil && s.Disk != nil {
		_, _ = fmt.Fprintf(tw, "disk\t%s\n", diskWords(s))
	}
	if v.WakeError != "" {
		_, _ = fmt.Fprintf(tw, "wake failed\t%s\n", printable(v.WakeError))
		if v.WakeErrorSince != nil {
			_, _ = fmt.Fprintf(tw, "wakes failing\tsince %s\n", *v.WakeErrorSince)
		}
	}
	switch {
	case v.ConversationError == "", v.Status == agentNotRunning:
	case launchModes[v.Mode] == string(domain.LaunchTUI):
		_, _ = fmt.Fprintf(tw, "agent not running\t%s\n", printable(v.ConversationError))
	default:
		_, _ = fmt.Fprintf(tw, "conversation\tnot restored: %s\n", printable(v.ConversationError))
	}
	if m := v.Machine; m != nil {
		_, _ = fmt.Fprintf(tw, "machine\t%s\n", machineWords(*m))
		if m.SavedAt != nil {
			_, _ = fmt.Fprintf(tw, "last saved\t%s\n", m.SavedAt.Local().Format("2006-01-02 15:04"))
		}
		if m.SaveError != "" {
			_, _ = fmt.Fprintf(tw, "save failed\t%s\n", printable(m.SaveError))
		}
	}
	_, _ = fmt.Fprintf(tw, "workspace\t%s (%s)\n", v.Workspace, v.WorkspaceID)
	_, _ = fmt.Fprintf(tw, "branch\t%s\n", printable(cmp.Or(v.WorkingBranch, v.Branch)))
	if v.WorkingBranch != "" && v.WorkingBranch != v.Branch {
		_, _ = fmt.Fprintf(tw, "backup\t%s\n", printable(v.Branch))
	}
	if pr := v.StartPR; pr != nil {
		_, _ = fmt.Fprintf(tw, "started from\t%s#%d (%s:%s into %s)\n", pr.Repository, pr.Number, pr.HeadRepository, printable(pr.HeadBranch), printable(pr.BaseBranch))
	}
	_, _ = fmt.Fprintf(tw, "state\t%s\n", v.State)
	_, _ = fmt.Fprintf(tw, "agent\t%s\n", v.Agent)
	_, _ = fmt.Fprintf(tw, "mode\t%s\n", v.Mode)
	if v.ParentRunID != "" {
		_, _ = fmt.Fprintf(tw, "parent\t%s\n", parentCell(v.ParentRunID, v.Detached))
	}
	if v.OldestUnackedAt != nil {
		_, _ = fmt.Fprintf(tw, "mail\t%d not acknowledged, oldest sent %s\n", v.UnackedMessages, *v.OldestUnackedAt)
	}
	if controller != "" {
		_, _ = fmt.Fprintf(tw, "controller\t%s\n", controller)
	}
	for _, wc := range v.WaitConditions {
		_, _ = fmt.Fprintf(tw, "until\t%s %s %s\n", wc.ID, wc.Spec, cmp.Or(wc.Outcome, wc.State))
	}
	if v.AccountLogin != "" {
		login := v.AccountLogin
		if v.AccountLoginName != "" {
			login = v.AccountLoginName + " (" + v.AccountLogin + ")"
		}
		if v.AccountLoginPerUse {
			login += ", billed per use"
		}
		_, _ = fmt.Fprintf(tw, "login\t%s\n", login)
	}
	if v.Report != nil {
		_, _ = fmt.Fprintf(tw, "report\t%s: %s\n", v.Report.Outcome, printable(v.Report.Summary))
	}
	if v.PermissionPrompts != "" {
		_, _ = fmt.Fprintf(tw, "permission prompts\t%s\n", v.PermissionPrompts)
	}
	for _, in := range v.PendingInputs {
		_, _ = fmt.Fprintf(tw, "pending\t%s %s\n", in.Kind, in.RequestID)
	}
	for _, r := range v.PublishRefusals {
		_, _ = fmt.Fprintf(tw, "unpublished\t%s: %s\n", printable(r.Branch), refusalWords(r))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	return printPublishErrors(w, v.ID, v.PublishRefusals, false)
}

// ending reports a sandbox whose end or release saves its session's work
// and removes it.
func ending(s *protocol.RunSandbox) bool {
	return s != nil && (s.State == protocol.SandboxEnding || s.State == protocol.SandboxReleasing)
}

// diskWords is a measured sandbox's size against its limit, and its parts.
func diskWords(s *protocol.RunSandbox) string {
	d := s.Disk
	line := protocol.DiskSize(d.Bytes)
	switch {
	case d.LimitBytes == 0:
		line += ", no limit"
	case d.BoundBytes > 0 && d.Bytes >= d.BoundBytes:
		line += fmt.Sprintf(" of a %s limit; at its limit, so writes in it fail until files are deleted", protocol.DiskSize(d.LimitBytes))
	case d.AllowanceBytes > 0:
		line += fmt.Sprintf(" of a %s limit; it started over it, at %s, which it may keep, and writes fail once it grows", protocol.DiskSize(d.LimitBytes), protocol.DiskSize(d.AllowanceBytes))
	default:
		line += fmt.Sprintf(" of a %s limit", protocol.DiskSize(d.LimitBytes))
	}
	var parts []string
	for _, p := range []struct {
		name string
		n    int64
	}{
		{"root disk", d.Parts.Root}, {"data disk with /tmp", d.Parts.Data}, {"build cache", d.Parts.Cache}, {"agent state", d.Parts.State},
		{"checkouts", d.Parts.Checkouts}, {"saved memory", d.Parts.Memory}, {"checkout base", d.Parts.Base},
	} {
		if p.n > 0 {
			parts = append(parts, p.name+" "+protocol.DiskSize(p.n))
		}
	}
	if len(parts) > 0 {
		line += " (" + strings.Join(parts, ", ") + ")"
	}
	return line + " at " + d.MeasuredAt
}

// sandboxCell is r's sandbox state, with its size once measured. An older
// server sends no sandbox, only whether the session sleeps.
func sandboxCell(r protocol.Run) string {
	if r.Machine == nil {
		return sandboxState(r)
	}
	return strings.TrimSpace(sandboxState(r) + " on " + machineWords(*r.Machine))
}

// machineWords names a session's machine, and says when it does not answer.
func machineWords(m protocol.RunMachine) string {
	switch m.State {
	case protocol.RunMachineUnreachable:
		return printable(m.Name) + " (unreachable)"
	case protocol.RunMachineLost:
		return printable(m.Name) + " (gone)"
	}
	return printable(m.Name)
}

func sandboxState(r protocol.Run) string {
	switch {
	case r.Sandbox != nil && r.Sandbox.Disk != nil:
		return r.Sandbox.State + " " + protocol.DiskSize(r.Sandbox.Disk.Bytes)
	case r.Sandbox != nil:
		return r.Sandbox.State
	case r.AsleepSince != nil:
		return protocol.SandboxAsleep
	}
	return ""
}

// refusalWords is an unpublished branch's outcome in words, with its commit.
func refusalWords(r protocol.PublishRefusal) string {
	words := publishOutcomeWords(r.Outcome)
	if r.Head != "" {
		words += ", commit " + r.Head
	}
	return words
}

// publishOutcomeWords names an unpublished branch's outcome as the
// dashboard's Branch not published box does.
func publishOutcomeWords(outcome string) string {
	switch domain.PublishOutcome(outcome) {
	case domain.PublishCommitFailed:
		return "the final commit failed"
	case domain.PublishFailed:
		return "the final publish failed"
	case domain.PublishRefused:
		return "refused: over the workspace's size bound"
	case domain.PublishBranchMoved:
		return "a member moved the branch"
	case domain.PublishBranchDeleted:
		return "a member deleted the branch"
	case domain.PublishCheckoutKept:
		return "the server keeps its checkout"
	}
	return outcome
}

// printPublishErrors prints the error of each failed commit or publish and
// why each checkout is kept, but not for one a republish just left untried,
// then why each untried one is not tried, the command that publishes the
// others again, and the commands that take up or discard a kept checkout.
func printPublishErrors(w io.Writer, runID string, refusals []protocol.PublishRefusal, republished bool) error {
	retry := false
	for _, r := range refusals {
		retry = retry || r.Retry
		if r.Error == "" || republished && !r.Retry {
			continue
		}
		what := "git's error for " + printable(r.Branch)
		if r.Outcome == string(domain.PublishCheckoutKept) {
			what = "why the server keeps the checkout of " + printable(r.Branch)
		}
		indented := "  " + strings.ReplaceAll(printableLines(r.Error), "\n", "\n  ")
		if _, err := fmt.Fprintf(w, "%s:\n%s\n", what, indented); err != nil {
			return err
		}
	}
	for _, r := range refusals {
		if r.Retry || r.RetryReason == "" {
			continue
		}
		if _, err := fmt.Fprintf(w, "%s is not tried again: %s\n", printable(r.Branch), printable(r.RetryReason)); err != nil {
			return err
		}
	}
	if retry {
		if _, err := fmt.Fprintf(w, "publish again now: %s republish %s\n", cli.SelfCommand(), runID); err != nil {
			return err
		}
	}
	if !slices.ContainsFunc(refusals, func(r protocol.PublishRefusal) bool { return r.Kept }) {
		return nil
	}
	_, err := fmt.Fprintf(w, named("work in the kept checkout: cloudfield resume %s\ndelete it and the work only it holds: cloudfield discard %s\n"), runID, runID)
	return err
}

func runShow(c *protocol.Client, w io.Writer, runID string, asJSON bool) error {
	r, err := getRun(c, runID)
	if err != nil {
		return err
	}
	listed, err := attentionList(c, r.WorkspaceID)
	if err != nil {
		return err
	}
	items := listed.Items
	normalizeActivity(&r, listed)
	v, err := runViewOf(c, r, items)
	if err != nil {
		return err
	}
	if asJSON {
		for _, it := range items {
			if it.RunID == r.ID && it.Question != nil {
				v.Questions = append(v.Questions, it.Question)
			}
		}
		for _, it := range listed.Optional {
			if it.RunID == r.ID {
				v.Optional = append(v.Optional, it.Question)
			}
		}
		return writeJSON(w, v)
	}
	var controller string
	if v.ControllerMemberID != "" {
		names, nerr := memberNames(c)
		if nerr != nil {
			return nerr
		}
		controller = nameOrID(names, v.ControllerMemberID)
	}
	if err = printRunView(w, v, controller); err != nil {
		return err
	}
	if err = printNeeds(w, r, items); err != nil {
		return err
	}
	if waitsOnAnother(r, items) {
		if _, err = fmt.Fprintf(w, "%s waits on another member\n", r.ID); err != nil {
			return err
		}
	}
	for _, it := range listed.Optional {
		if it.RunID == r.ID {
			if _, err = fmt.Fprintln(w, "Optional:", strings.Join(needLines(it, r), "\n")); err != nil {
				return err
			}
		}
	}
	return nil
}

// A generic needs-you state must not turn an optional question into a
// request for another member. Keep independent needs, even when only the
// other member sees the request itself. Older interrupted turns also carry
// the old needs-you state until the next status change.
func normalizeActivity(r *protocol.Run, listed protocol.AttentionListResult) {
	if r.Activity != string(domain.ActivityNeedsYou) || r.Paused || !domain.RunStatus(r.Status).Live() ||
		len(r.PendingInputs) != 0 || r.UnansweredQuestions != 0 || r.ConversationError != "" || r.Stalled != "" || r.NeedsYouSince != nil {
		return
	}
	matches := func(it protocol.AttentionItem) bool { return it.RunID == r.ID }
	if needsYou(*r) && (r.Reason != "" || !slices.ContainsFunc(listed.Optional, matches)) {
		return
	}
	if slices.ContainsFunc(listed.Items, matches) {
		return
	}
	r.Activity = string(domain.ActivityWaiting)
	if r.Status == string(domain.RunRunning) {
		r.Activity = string(domain.ActivityWorking)
	}
}

// attention.list leaves out a run only another member can answer.
func waitsOnAnother(r protocol.Run, items []protocol.AttentionItem) bool {
	return sessionNeedsYou(r) && !slices.ContainsFunc(items, func(it protocol.AttentionItem) bool { return it.RunID == r.ID })
}

func sessionNeedsYou(r protocol.Run) bool {
	if r.Machine != nil && domain.RunStatus(r.Status).Live() {
		switch r.Machine.State {
		case protocol.RunMachineLost:
			return true
		case protocol.RunMachineUnreachable:
			// The server reports working agents as disconnected during an outage.
			if r.Activity == string(domain.ActivityDisconnected) {
				r.Activity = ""
			}
		}
	}
	return needsYou(r)
}

// needsYou selects the runs that need a member, by the rule push
// notifications and the dashboard share (domain.Run.NeedsAttention), and a
// live run with no conversation open, which attention.list lists too: a
// Standard session whose agent is not running reads as waiting.
func needsYou(r protocol.Run) bool {
	return domainRun(r).NeedsAttention(r.Paused) || !r.Paused && domain.RunStatus(r.Status).Live() && r.ConversationError != ""
}

func domainRun(r protocol.Run) *domain.Run {
	return &domain.Run{
		Status: domain.RunStatus(r.Status), Activity: domain.RunActivity(r.Activity), Reason: r.Reason,
		OutcomeUnseen: r.OutcomeUnseen, Review: domain.RunReview(r.Review),
		ParentRunID: domain.RunID(r.ParentRunID), Detached: r.Detached, OpenSubsessions: r.OpenSubsessions,
	}
}

// plural renders a count with its noun, so the notice reads as a sentence
// rather than a field.
func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s is", noun)
	}
	return fmt.Sprintf("%d %ss are", n, noun)
}

// parentCell marks a detached subsession, whose outcome is its own member's
// and no longer its parent's.
func parentCell(parentID string, detached bool) string {
	if detached {
		return parentID + " (detached)"
	}
	return parentID
}

// The widest a TITLE, a TASK and an OVERLAP path print, so a row fits a
// terminal whatever the session holds.
const (
	titleCell = 60
	taskCell  = 80
	pathCell  = 48
)

// clipCell holds s to n characters; a cut one ends in "...".
func clipCell(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n-3]) + "..."
}

// overlapCell names the first peer of a session's overlaps, its first
// shared file and how many more there are, then how many other sessions
// overlap. A server from before file counts sends every path instead.
func overlapCell(o protocol.Overlap, memberName func(string) string) string {
	first := o.With[0]
	var cell strings.Builder
	if len(first.Files) > 0 {
		path := []rune(first.Files[0])
		if len(path) > pathCell {
			path = append([]rune("..."), path[len(path)-pathCell+3:]...)
		}
		cell.WriteString(string(path))
		if more := max(first.FileCount, len(first.Files)) - 1; more > 0 {
			fmt.Fprintf(&cell, " +%d", more)
		}
	}
	cell.WriteString(" with " + memberName(first.MemberID))
	if more := len(o.With) - 1; more > 0 {
		fmt.Fprintf(&cell, "; +%d sessions", more)
	}
	return cell.String()
}

// renderRuns writes the table to w, filtering archived runs independently of
// status. With onlyNeedsYou it then writes what each listed run needs to
// stderr, so a pipeline reading the table sees the table alone.
func renderRuns(w, stderr io.Writer, runs []protocol.Run, memberName func(string) string, overlapOf map[string]string, items runAttention, onlyNeedsYou, archived bool) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "ID\tSTATUS\tSANDBOX\tAGENT\tMODE\tMEMBER\tACCOUNT\tPARENT\tMAIL\tOVERLAP\tTITLE\tTASK"); err != nil {
		return err
	}
	var needs strings.Builder
	for _, r := range runs {
		if (r.ArchivedAt != nil) != archived {
			continue
		}
		if onlyNeedsYou && !items.needs(r) {
			continue
		}
		title := r.Title
		if title == "" {
			title = r.Task
		}
		title = clipCell(printable(strings.ReplaceAll(strings.TrimSpace(title), "\n", " ")), titleCell)
		task := clipCell(printable(strings.ReplaceAll(strings.TrimSpace(r.Task), "\n", " ")), taskCell)
		account := memberName(r.AccountMemberID)
		if r.AccountLogin != "" {
			account += ", login " + cmp.Or(r.AccountLoginName, r.AccountLogin)
		}
		if r.AccountLoginPerUse {
			account += ", billed per use"
		}
		status := displayStatus(r)
		if r.ConversationError != "" && !standardRun(r) {
			status += " (conversation not restored)"
		}
		mail := ""
		if r.UnackedMessages > 0 {
			mail = strconv.Itoa(r.UnackedMessages)
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			r.ID, status, sandboxCell(r), r.Harness, modeName(r.Mode), memberName(r.MemberID), account, parentCell(r.ParentRunID, r.Detached), mail, overlapOf[r.ID], title, task); err != nil {
			return err
		}
		if !onlyNeedsYou {
			continue
		}
		if err := printNeeds(&needs, r, items[r.ID]); err != nil {
			return err
		}
		if waitsOnAnother(r, items[r.ID]) {
			_, _ = fmt.Fprintf(&needs, named("%s waits on another member; cloudfield sessions %s shows its state\n"), r.ID, r.ID)
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if needs.Len() == 0 {
		return nil
	}
	_, err := fmt.Fprint(stderr, "\n", needs.String())
	return err
}

const agentNotRunning = "Agent not running"

// displayStatus is the dashboard's label for a live run's state, else for
// its status. A reported success awaiting review (domain.Run.AwaitsReview)
// is Finished: review, live or completed, once no subsession of it is
// open; a subsession's, which is for its parent agent only, is Finished:
// reported to its parent. A live Standard run whose terminal runs a shell
// is Agent not running.
func displayStatus(r protocol.Run) string {
	switch run := domainRun(r); {
	case run.WaitsForSubsessions(false):
		if run.OpenSubsessions == 1 {
			return "Waiting for 1 subsession"
		}
		return fmt.Sprintf("Waiting for %d subsessions", run.OpenSubsessions)
	case run.AwaitsReview(false):
		return "Finished: review"
	case run.OutcomeHeld() && (run.Review == domain.ReviewReady || run.Review == domain.ReviewLater):
		return "Finished: reported to its parent"
	case run.Status.Live() && standardRun(r) && r.ConversationError != "":
		return agentNotRunning
	}
	if label, ok := activityLabels[domain.RunActivity(r.Activity)]; ok {
		if r.Wait != nil && waitLabels[r.Wait.Kind] != "" {
			label += " (" + waitLabels[r.Wait.Kind] + ")"
		}
		return label
	}
	if label, ok := statusLabels[domain.RunStatus(r.Status)]; ok {
		return label
	}
	return r.Status
}

var activityLabels = map[domain.RunActivity]string{
	domain.ActivityWorking:       "Working",
	domain.ActivityWaitingAgents: "Waiting for agents",
	domain.ActivityWaitingCI:     "Waiting for CI",
	domain.ActivityWaitingTools:  "Waiting for process",
	domain.ActivityWaiting:       "Waiting",
	domain.ActivityIdle:          "Waiting",
	domain.ActivityNeedsYou:      "Needs you",
	domain.ActivityFinished:      "Finished",
	domain.ActivityAnswered:      "Answered",
	domain.ActivityFailed:        "Failed",
	domain.ActivityDisconnected:  "Disconnected",
}

// waitLabels qualify a waiting state the conditions behind it do not back.
var waitLabels = map[domain.WaitEvidence]string{
	domain.WaitSourceUnknown: "status unknown",
	domain.WaitFault:         "wait fault",
}

var statusLabels = map[domain.RunStatus]string{
	domain.RunQueued:         "Queued",
	domain.RunProvisioning:   "Provisioning",
	domain.RunRunning:        "Running",
	domain.RunNeedsAttention: "Waiting",
	domain.RunCompleted:      "Completed",
	domain.RunMerged:         "Merged",
	domain.RunAbandoned:      "Closed",
	domain.RunFailed:         "Failed",
	domain.RunInterrupted:    "Interrupted",
}

func runRuns(args []string) error {
	fs := newFlagSet("sessions")
	onlyNeedsYou := fs.Bool("needs-you", false, "list sessions with a decision or blocker that needs a member, then on stderr what each needs from you with the command that answers it, or that it waits on another member; optional questions appear in session details")
	archived := fs.Bool("archived", false, "list only archived sessions")
	all := fs.Bool("all", false, "list every finished session, not only the newest 100")
	asJSON := fs.Bool("json", false, "print a JSON array, or with a session id one JSON object: id, workspace_id, workspace, status, state, reason, warning, pending_inputs, branch, report, agent, mode, parent_run_id, unacked_messages, wait_conditions, controller_member_id, sandbox, last_interruption and console_command when available, and on an added login account_login, account_login_name, account_login_per_use")
	runID := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		runID, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if runID == "" && fs.NArg() == 1 {
		runID = fs.Arg(0)
	} else if fs.NArg() > 0 {
		return errors.New(named("usage: cloudfield sessions [--needs-you|--archived] [--all] [--json]\n   or: cloudfield sessions <session-id> [--json]"))
	}
	if *onlyNeedsYou && *archived {
		return errors.New(named("cloudfield sessions: --needs-you and --archived cannot be used together"))
	}
	if runID != "" {
		if *onlyNeedsYou || *archived || *all {
			return errors.New(named("cloudfield sessions <session-id> shows one session: drop --needs-you, --archived and --all"))
		}
		return withControl(func(c *protocol.Client) error { return runShow(c, os.Stdout, runID, *asJSON) })
	}
	return withControl(func(c *protocol.Client) error {
		return listRuns(c, os.Stdout, os.Stderr, *onlyNeedsYou, *archived, *all, *asJSON)
	})
}

// readRuns reads run.list, and with all every later page of each
// workspace's finished sessions. It returns how many finished sessions the
// server holds past the ones read.
func readRuns(c *protocol.Client, p protocol.RunListParams, all bool) ([]protocol.Run, int, error) {
	var rl protocol.RunListResult
	if err := c.Call(protocol.MethodRunList, p, &rl); err != nil {
		return nil, 0, err
	}
	// A finished session the first answer lists as current is on its page too.
	read := make(map[string]bool, len(rl.Runs))
	for _, r := range rl.Runs {
		read[r.ID] = true
	}
	older := 0
	for _, h := range rl.History {
		if p.Archived {
			older += h.Archived
		} else {
			older += h.Finished
		}
		for all && h.NextBefore != "" {
			var page protocol.RunListResult
			if err := c.Call(protocol.MethodRunList, protocol.RunListParams{WorkspaceID: h.WorkspaceID, Archived: p.Archived, IncludeReports: p.IncludeReports, Before: h.NextBefore}, &page); err != nil {
				return nil, 0, err
			}
			for _, r := range page.Runs {
				if !read[r.ID] {
					read[r.ID] = true
					rl.Runs = append(rl.Runs, r)
				}
			}
			h.NextBefore = ""
			for _, next := range page.History {
				if next.WorkspaceID == h.WorkspaceID {
					h.NextBefore = next.NextBefore
				}
			}
		}
	}
	for _, r := range rl.Runs {
		if domain.RunStatus(r.Status).Terminal() && (r.ArchivedAt != nil) == p.Archived {
			older--
		}
	}
	return rl.Runs, max(older, 0), nil
}

// An ended subsession's question may still reach its live parent, and a
// failed launch can need a decision. Fetch those sessions by id instead
// of walking every page of history.
func addMissingRuns(c *protocol.Client, runs []protocol.Run, items runAttention, reports bool) ([]protocol.Run, error) {
	missing := make(map[string]bool, len(items))
	for id := range items {
		missing[id] = true
	}
	for _, r := range runs {
		delete(missing, r.ID)
	}
	ids := make([]string, 0, len(missing))
	for id := range missing {
		ids = append(ids, id)
	}
	for batch := range slices.Chunk(ids, protocol.RunListPage) {
		var extra protocol.RunListResult
		if err := c.Call(protocol.MethodRunList, protocol.RunListParams{IDs: batch, IncludeReports: reports}, &extra); err != nil {
			return nil, err
		}
		runs = append(runs, extra.Runs...)
	}
	return runs, nil
}

func listRuns(c *protocol.Client, stdout, stderr io.Writer, onlyNeedsYou, archived, all, asJSON bool) error {
	runs, older, err := readRuns(c, protocol.RunListParams{ActiveOnly: onlyNeedsYou, Archived: archived, IncludeReports: asJSON}, all)
	if err != nil {
		return err
	}
	var items runAttention
	if !archived {
		listed, err := attentionList(c, "")
		if err != nil {
			return err
		}
		items = indexAttention(listed.Items)
		for i := range runs {
			normalizeActivity(&runs[i], listed)
		}
		if onlyNeedsYou && len(items) != 0 {
			runs, err = addMissingRuns(c, runs, items, asJSON)
			if err != nil {
				return err
			}
		}
	}
	// On stderr, so it never lands in a pipeline reading the list.
	noteOlder := func() {
		if older > 0 {
			_, _ = fmt.Fprintf(stderr, "\n%s not listed: add --all\n", plural(older, "older finished session"))
		}
	}
	if asJSON {
		listed := slices.DeleteFunc(runs, func(r protocol.Run) bool {
			return (r.ArchivedAt != nil) != archived || onlyNeedsYou && !items.needs(r)
		})
		views, err := listRunViews(c, listed, items)
		if err != nil {
			return err
		}
		if err := writeJSON(stdout, views); err != nil {
			return err
		}
		noteOlder()
		return nil
	}
	var ml protocol.MemberListResult
	if err := c.Call(protocol.MethodMemberList, struct{}{}, &ml); err != nil {
		return err
	}
	var ol protocol.RunOverlapsResult
	if err := c.Call(protocol.MethodRunOverlaps, struct{}{}, &ol); err != nil {
		return err
	}
	colorOf := map[string]string{}
	nameOf := map[string]string{}
	for _, m := range ml.Members {
		colorOf[m.ID] = m.Color
		nameOf[m.ID] = m.DisplayName
	}
	f, isFile := stdout.(*os.File)
	color := isFile && term.IsTerminal(int(f.Fd()))
	memberName := func(id string) string {
		name := nameOf[id]
		if name == "" {
			name = id
		}
		if color {
			name = attribution.Sprint(colorOf[id], name)
		}
		return name
	}
	overlapOf := map[string]string{}
	for _, o := range ol.Overlaps {
		overlapOf[o.RunID] = overlapCell(o, memberName)
	}
	waiting := 0
	if !onlyNeedsYou && !archived {
		// Include decisions on older sessions outside this page, but use
		// the same eligibility as --needs-you for every session we read.
		waiting = len(items)
		for _, r := range runs {
			if len(items[r.ID]) != 0 {
				waiting--
			}
			if r.ArchivedAt == nil && items.needs(r) {
				waiting++
			}
		}
	}
	if err := renderRuns(stdout, stderr, runs, memberName, overlapOf, items, onlyNeedsYou, archived); err != nil {
		return err
	}
	// The notice goes to stderr so it never lands in a pipeline reading
	// the table, and it is skipped when the table already is the answer.
	if waiting > 0 && !onlyNeedsYou && !archived {
		_, _ = fmt.Fprintf(stderr, named("\n%s waiting for a member: cloudfield sessions --needs-you\n"),
			plural(waiting, "session"))
	}
	noteOlder()
	return nil
}
