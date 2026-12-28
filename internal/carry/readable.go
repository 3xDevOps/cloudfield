package carry

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// HiddenLine is what an agent outside a carried session's tree reads in
// place of text the session wrote, with the name of the tree's owner;
// HiddenLineNoName when that name cannot be read.
const (
	HiddenLine       = "Only %s and this session's own sessions' agents can read what a carried session writes."
	HiddenLineNoName = "Only the owner and this session's own sessions' agents can read what a carried session writes."
)

// HiddenTitle is what such an agent reads in place of a title the session
// set, with the name of the tree's owner, or hiddenOwner when that name
// cannot be read.
const HiddenTitle = "%s's carried session"

const hiddenOwner = "Its owner"

// waitedSummary starts the scheduler's reason for a wait that went stale
// (its waitedReasonPrefix); after the span, ": " and the agent's summary.
const waitedSummary = "no update for "

// exitedLine starts the scheduler's reason for a failed exit (exitIntent)
// that goes on with the last line the agent printed.
var exitedLine = regexp.MustCompile(`^agent exited -?\d+: `)

// sandboxStopped starts the scheduler's reason for a sandbox that stopped
// (sandboxExit). It may end with the last line the agent printed, with
// nothing to tell the two apart, so serverStop matches each cause a runtime
// or the scheduler gives, alone or with the scheduler's cleanupNotes.
const sandboxStopped = "Sandbox stopped: "

var serverStop = regexp.MustCompile(`^(?:` +
	`The sandbox disappeared without an exit status\. The cause is unknown\.|` +
	`The runtime reported status -?\d+\. The cause is unknown\.|` +
	`Docker recorded an out-of-memory kill \(exit code \d+, OOMKilled=true\)\.|` +
	`Docker reported exit code \d+\. The cause is unknown\.|` +
	`Remote VM or main process exited with code 255; cause unknown|` +
	`Guest requested a reboot; cause unknown|` +
	`Guest kernel panic stopped the VM|` +
	`(?:Host out-of-memory killer \(oom-kill\); )?(?:VM file service stopped; |VM powered off; )?(?:` +
	`VM stopped; cause unknown|` +
	`(?:Cloud Hypervisor|VM monitor) killed by signal \d+(?: \(SIG[A-Z0-9]+\))?|` +
	`Cloud Hypervisor exited with code \d+|` +
	`VM monitor exited with code \d+; cause unknown)` +
	`)(?:; (?:` +
	`evidence unavailable: session checkout missing|` +
	`evidence unavailable: evidence storage limit exceeded|` +
	`work could not be captured: the session VM stopped before its final commit and is gone` +
	`(?:; the checkout's changes since the branch's last published commit are lost)?))?$`)

// agentAnswers start the reasons that go on with an error the agent
// answered the server with (the scheduler's acpTurnFailedReason, and its
// appServerFailedReason once the app-server was reached).
var agentAnswers = []string{"enhanced turn failed: ", "codex app-server unavailable: codex app-server: "}

// agentOutput are in any reason that holds what an agent printed on its
// error output (the scheduler's adapterError), a JSON-RPC error it answered,
// the guest kernel's line that names the process it killed, or the id the
// agent gave its conversation (acphost.RestoreError and its adopt).
var agentOutput = []string{"; stderr: ", `{"code":`, ": Killed process ", "restore conversation ", `adopt session "`}

// leftOut stands where the scheduler left out the middle of a long reason
// (publicRunStatusReason). The words that tell the session's part, such as
// agentOutput or domain.ResetFailed, may go with it, so such a reason reads
// as the session's, but for one that starts with launchFailed, written
// before the session's agent ran, and a refused start
// (domain.CarriedRefusal).
const (
	leftOut      = " ... "
	launchFailed = "provisioning: "
)

// serverWait matches what the scheduler writes after
// domain.WaitBrokenReasonPrefix: conditions by their kind (waitName), a pull
// request nobody queued (readyNotQueued), a store that cannot be read
// (conditionsUnread), mail that started no turn (owedText) and the message
// behind a turn of an earlier release. Any other is of an earlier release
// and names a condition the session's agent chose.
var serverWait = regexp.MustCompile(`^` + serverWaitItem + `(?:; ` + serverWaitItem + `)*$`)

const (
	waitKind = `(?:a pull request's (?:merge|checks)|a commit's checks|another session's (?:end|report)|a terminal command's exit|a set time|a condition)`

	serverWaitItem = `(?:` +
		waitKind + ` (?:resolved|expired|errored), but the agent was not woken|` +
		`cannot read ` + waitKind + ` for over [0-9hms]+, so the agent will not be woken|` +
		waitKind + ` (?:resolved|expired|error); the agent was told at ` + reasonTime + ` and started no turn|` +
		`a pull request this session waits on can merge and is not queued` + domain.MergeOrQueueIt + `|` +
		`cannot read this session's wait conditions for over [0-9hms]+, so the agent will not be woken|` +
		`(?:a Cloudfield notice|mail from another session|mail from subsession \S+) arrived at ` + reasonTime + ` and started no turn|` +
		`a message has waited since ` + reasonTime + ` behind a turn that shows no progress` + domain.LegacyInterruptOrWait + `)`

	reasonTime = `\d{4}-\d\d-\d\d \d\d:\d\d UTC`
)

// serverStopReasons are the stop reasons of a turn ACP defines and those the
// server sets itself. An agent may answer a prompt with any other string,
// which goes on from domain.StoppedShortReasonPrefix.
var serverStopReasons = []string{"end_turn", "max_tokens", "max_turn_requests", "refusal", "cancelled", "interrupted", "error"}

// Viewer is who reads what a session wrote. A person, built by Person,
// reads everything. Every other Viewer is an agent: a session, with Run
// set, which reads as a session of its own tree whatever member it runs
// for, or an agent acting for Member, such as their Assistant or a
// connector.
type Viewer struct {
	Member domain.MemberID
	Run    domain.RunID
	person bool
}

// Person is member reading as a person.
func Person(member domain.MemberID) Viewer {
	return Viewer{Member: member, person: true}
}

// Readable reports whether reader may read what run wrote (readable).
func (s *Service) Readable(ctx context.Context, reader Viewer, run domain.RunID) bool {
	ok, _ := s.readable(ctx, reader, run)
	return ok
}

// readable reports whether reader may read what run wrote: a person
// always; an agent unless run writes as a carried session or once did
// (store WroteCarried), and then only the agents of the tree owner it
// wrote for, who it also returns, and the sessions of its tree. A failed
// read answers false.
func (s *Service) readable(ctx context.Context, reader Viewer, run domain.RunID) (bool, domain.MemberID) {
	if s == nil || reader.person {
		return true, ""
	}
	owner, err := s.store.WroteCarried(ctx, run)
	if err != nil {
		return false, ""
	}
	if owner == "" {
		return true, ""
	}
	if reader.Run == "" {
		return reader.Member == owner, owner
	}
	root, _, err := s.store.CarryTreeOwner(ctx, run)
	if err != nil {
		return false, owner
	}
	readerRoot, _, err := s.store.CarryTreeOwner(ctx, reader.Run)
	return err == nil && readerRoot == root, owner
}

// PullRequestWriter is the one of runs, the sessions that recorded one pull
// request, what the pull request holds reads as written by: the first
// whose text an agent of no member does not read (readable), else the
// first.
func (s *Service) PullRequestWriter(ctx context.Context, runs []domain.RunID) domain.RunID {
	for _, run := range runs {
		if ok, _ := s.readable(ctx, Viewer{}, run); !ok {
			return run
		}
	}
	if len(runs) == 0 {
		return ""
	}
	return runs[0]
}

// SessionReason reports whether a session's status reason is text the
// session wrote: a summary it reported (the only reason a run in an
// activity that shows one gives), a blocked or needs-input report, a
// reporter's own text, an agent's usage-limit message, a stale wait with
// its summary, a broken wait or a stall that names a condition its agent
// chose, a stop reason of its agent's own, a failed reset's error
// (domain.ResetFailed), or what its agent printed or answered as it failed
// (agentPrinted).
func SessionReason(reason string, activity domain.RunActivity) bool {
	if reason == "" {
		return false
	}
	if activity.ShowsSummary() || agentstatus.IsUsageLimitMessage(reason) || strings.Contains(reason, domain.ResetFailed) {
		return true
	}
	for _, prefix := range []string{domain.BlockedReasonPrefix, domain.NeedsInputReasonPrefix, agentstatus.ReasonReporterPrefix} {
		if strings.HasPrefix(reason, prefix) {
			return true
		}
	}
	if broken, ok := strings.CutPrefix(reason, domain.WaitBrokenReasonPrefix); ok {
		return !serverWait.MatchString(broken)
	}
	if stop, ok := strings.CutPrefix(reason, domain.StoppedShortReasonPrefix); ok {
		return !slices.Contains(serverStopReasons, stop)
	}
	return strings.HasPrefix(reason, waitedSummary) && strings.Contains(reason, ": ") || agentPrinted(reason)
}

// agentPrinted reports whether reason, of an agent or a sandbox that
// failed, holds what the agent printed or answered, or may have before its
// middle was left out.
func agentPrinted(reason string) bool {
	if cause, ok := strings.CutPrefix(reason, sandboxStopped); ok {
		return !serverStop.MatchString(cause)
	}
	if strings.Contains(reason, leftOut) && !strings.HasPrefix(reason, launchFailed) && !domain.CarriedRefusal(reason) {
		return true
	}
	return exitedLine.MatchString(reason) ||
		slices.ContainsFunc(agentAnswers, func(prefix string) bool { return strings.HasPrefix(reason, prefix) }) ||
		slices.ContainsFunc(agentOutput, func(mark string) bool { return strings.Contains(reason, mark) })
}

// serverConversationError matches a reason no conversation is open that
// holds the server's own words alone (domain.AgentExited).
var serverConversationError = func() *regexp.Regexp {
	why := `(?:` + strings.Join([]string{domain.ConversationUnrecorded, domain.ConversationLost, domain.ConversationNoResume + `\S+`,
		domain.ConversationInvalidID, domain.ConversationNewAsked}, `|`) + `)`
	return regexp.MustCompile(`^(?:` + why + `|(?:` + domain.AgentExited + `-?\d+|` + domain.TerminalShell + `)(?:; ` + why + `)?)$`)
}()

// Reads is what one reader reads of what sessions wrote. It reads each
// session's answer once; a long-lived reader takes a new Reads per read.
type Reads struct {
	s      *Service
	reader Viewer
	owners map[domain.RunID]hiding
}

// hiding is whether a reader reads the line in place of what a session
// wrote, and the name of its tree's owner, "" when it cannot be read.
type hiding struct {
	hidden bool
	owner  string
}

// Reads returns reader's Reads: nil, which hides nothing, for a person or
// a nil Service.
func (s *Service) Reads(reader Viewer) *Reads {
	if s == nil || reader.person {
		return nil
	}
	return &Reads{s: s, reader: reader, owners: map[domain.RunID]hiding{}}
}

// HidesNothing reports whether no session on the store is carried, so v
// reads every text as written. It is read from the store on each call.
func (v *Reads) HidesNothing() bool { return v == nil || v.s.store.CarriesNothing() }

// Line is the line reader reads in place of what run wrote, "" when it
// reads the text itself.
func (v *Reads) Line(ctx context.Context, run domain.RunID) string {
	h := v.hidden(ctx, run)
	switch {
	case !h.hidden:
		return ""
	case h.owner == "":
		return HiddenLineNoName
	}
	return fmt.Sprintf(HiddenLine, h.owner)
}

func (v *Reads) hidden(ctx context.Context, run domain.RunID) hiding {
	if v == nil || run == "" {
		return hiding{}
	}
	if h, ok := v.owners[run]; ok {
		return h
	}
	var h hiding
	if ok, owner := v.s.readable(ctx, v.reader, run); !ok {
		h = hiding{hidden: true, owner: v.s.ownerName(ctx, owner)}
	}
	v.owners[run] = h
	return h
}

func (s *Service) ownerName(ctx context.Context, owner domain.MemberID) string {
	if owner == "" || s.sessions == nil {
		return ""
	}
	if name, err := s.sessions.Name(ctx, owner); err == nil {
		return name
	}
	return ""
}

// Text is text run's session wrote as reader reads it, and whether it is
// the line in its place.
func (v *Reads) Text(ctx context.Context, run domain.RunID, text string) (string, bool) {
	if text == "" {
		return text, false
	}
	if line := v.Line(ctx, run); line != "" {
		return line, true
	}
	return text, false
}

// Reason is run's status reason as reader reads it: a reason the session
// wrote (SessionReason) is its text.
func (v *Reads) Reason(ctx context.Context, run domain.RunID, reason string, activity domain.RunActivity) (string, bool) {
	if !SessionReason(reason, activity) {
		return reason, false
	}
	return v.Text(ctx, run, reason)
}

// ConversationError is why run has no conversation open as reader reads it:
// the server's own words (serverConversationError) as written, and any
// other, which can hold what the agent process answered, as run's text.
func (v *Reads) ConversationError(ctx context.Context, run domain.RunID, why string) string {
	if serverConversationError.MatchString(why) {
		return why
	}
	why, _ = v.Text(ctx, run, why)
	return why
}

// Task is a session's task or purpose as reader reads it: a subsession's
// are the text its parent session gave child.start; a root's, a person's.
func (v *Reads) Task(ctx context.Context, parent domain.RunID, task string) (string, bool) {
	if parent == "" {
		return task, false
	}
	return v.Text(ctx, parent, task)
}

// Title is run's title as reader reads it: a title its agent set reads as
// HiddenTitle, one a person typed (store PersonTitle) as itself.
func (v *Reads) Title(ctx context.Context, run domain.RunID, title string) (string, bool) {
	if title == "" {
		return title, false
	}
	name := v.Name(ctx, run)
	if name == "" {
		return title, false
	}
	if typed, err := v.s.store.PersonTitle(ctx, run, title); err == nil && typed {
		return title, false
	}
	return name, true
}

// Name is what reader reads in place of a name run's session gave itself
// (HiddenTitle), "" when it reads the name.
func (v *Reads) Name(ctx context.Context, run domain.RunID) string {
	h := v.hidden(ctx, run)
	if !h.hidden {
		return ""
	}
	return fmt.Sprintf(HiddenTitle, cmp.Or(h.owner, hiddenOwner))
}

// Branch is run's branch as reader reads it, and whether it is hidden:
// empty when reader does not read run's text, unless a person typed the
// branch at launch; a name its agent gave or the server made from its task
// or title is hidden.
func (v *Reads) Branch(ctx context.Context, run domain.RunID, branch string, source domain.BranchSource) (string, bool) {
	if branch == "" || source == domain.BranchLaunch || v.Line(ctx, run) == "" {
		return branch, false
	}
	return "", true
}

// Base is the base branch of a session whose parent is parent as reader
// reads it: a base taken from the parent's branch (domain.BaseFromRun) is
// empty when reader does not read the parent's text, unless a person
// typed that branch at launch. A deleted parent's base is empty too, typed
// or not: its branch is gone with it.
func (v *Reads) Base(ctx context.Context, parent domain.RunID, base, source string) string {
	if base == "" || source != domain.BaseFromRun || parent == "" || v.Line(ctx, parent) == "" {
		return base
	}
	branch, how, err := v.s.store.BranchOf(ctx, parent)
	if err == nil && branch == base && how == domain.BranchLaunch {
		return base
	}
	return ""
}

// PRBase is the base branch of a pull request run opened as reader reads
// it: run's own base as Base reads it, any other branch as it is.
func (v *Reads) PRBase(ctx context.Context, run *domain.Run, base string) string {
	if base != run.BaseBranch {
		return base
	}
	return v.Base(ctx, run.ParentRunID, base, run.BaseSource)
}

// Head is the head branch of a pull request run opened as reader reads it:
// run's own branch, or one of its repos', as Branch reads it; any other
// branch as one its agent named.
func (v *Reads) Head(ctx context.Context, run *domain.Run, head string) string {
	var source domain.BranchSource
	if head == run.Branch || slices.ContainsFunc(run.Extras, func(r domain.RunRepo) bool { return r.Branch == head }) {
		source = run.BranchSource
	}
	head, _ = v.Branch(ctx, run.ID, head, source)
	return head
}

// WireRun puts in r, in place of each field its session or its parent
// session wrote that reader does not read, the line, and marks the field;
// such a reader reads no model or effort of the session, and no name of a
// branch its checkout switched to.
func (v *Reads) WireRun(ctx context.Context, r *protocol.Run) {
	id, parent := domain.RunID(r.ID), domain.RunID(r.ParentRunID)
	r.Reason, r.ReasonRedacted = v.Reason(ctx, id, r.Reason, domain.RunActivity(r.Activity))
	var purpose bool
	r.Task, r.TaskRedacted = v.Task(ctx, parent, r.Task)
	r.ChildPurpose, purpose = v.Task(ctx, parent, r.ChildPurpose)
	r.TaskRedacted = r.TaskRedacted || purpose
	r.Title, r.TitleRedacted = v.Title(ctx, id, r.Title)
	r.BaseBranch = v.Base(ctx, parent, r.BaseBranch, r.BaseSource)
	for i := range r.Repos {
		if r.Repos[i].Primary {
			r.Repos[i].BaseBranch = r.BaseBranch
		}
	}
	if r.Branch, r.BranchRedacted = v.Branch(ctx, id, r.Branch, domain.BranchSource(r.BranchSource)); r.BranchRedacted {
		for i := range r.Repos {
			r.Repos[i].Branch = ""
		}
	}
	if v.Line(ctx, id) != "" {
		r.Model, r.RefusedModel, r.ModelError, r.Effort = "", "", "", ""
		r.WorkingBranch = ""
		for i := range r.Repos {
			r.Repos[i].WorkingBranch = ""
		}
	}
}

// Wait is run's wait as reader reads it: its detail, which names the
// conditions its agent chose and what their sources said, reads as the
// line, and its source's error is left out.
func (v *Reads) Wait(ctx context.Context, run domain.RunID, w *domain.RunWait) *domain.RunWait {
	if w == nil || w.Detail == "" && w.Error == "" {
		return w
	}
	line := v.Line(ctx, run)
	if line == "" {
		return w
	}
	read := *w
	read.Detail, read.Error = line, ""
	return &read
}

// WireRefusals is WireRun on r's wait (Wait), its conversation error
// (ConversationError), its unpublished branches and its refused checkout,
// read after WireRun: git's error and the note that gives it, which a
// commit hook writes, and what a session VM reported read as the line, and
// a branch only as WireRun left r's branches.
func (v *Reads) WireRefusals(ctx context.Context, r *protocol.Run) {
	line := v.Line(ctx, domain.RunID(r.ID))
	if line == "" {
		return
	}
	r.Wait = v.Wait(ctx, domain.RunID(r.ID), r.Wait)
	r.ConversationError = v.ConversationError(ctx, domain.RunID(r.ID), r.ConversationError)
	r.PublishRefusals = slices.Clone(r.PublishRefusals)
	for i := range r.PublishRefusals {
		p := &r.PublishRefusals[i]
		if r.BranchRedacted || p.Branch != r.Branch && !slices.ContainsFunc(r.Repos, func(repo protocol.RunRepo) bool { return repo.Branch == p.Branch }) {
			p.Branch = ""
		}
		p.Note = line
		if p.Error != "" {
			p.Error = line
		}
	}
	if r.CheckoutRefused != nil {
		c := *r.CheckoutRefused
		c.Error = line
		if c.Reported != "" {
			c.Reported = line
		}
		r.CheckoutRefused = &c
	}
}

// WireChild is WireRun on subsession c, whose run is nil while it has
// none: its purpose is its parent's text, its report its own, its error
// the run's status reason when it is one, and its branch, with no run, a
// name its agent gave.
func (v *Reads) WireChild(ctx context.Context, c *protocol.Child, run *domain.Run) {
	id := domain.RunID(c.RunID)
	c.Purpose, c.PurposeRedacted = v.Task(ctx, domain.RunID(c.ParentRunID), c.Purpose)
	if run != nil && c.Error != "" && c.Error == run.Reason {
		c.Error, c.ErrorRedacted = v.Reason(ctx, id, c.Error, run.Activity)
	}
	var source domain.BranchSource
	if run != nil {
		source = run.BranchSource
	}
	c.Branch, c.BranchRedacted = v.Branch(ctx, id, c.Branch, source)
	if v.Line(ctx, id) != "" {
		c.Model = ""
	}
	if c.Report != nil {
		c.Report.Summary, c.Report.SummaryRedacted = v.Text(ctx, id, c.Report.Summary)
	}
}

// WireReport is WireRun on a stored report.
func (v *Reads) WireReport(ctx context.Context, r *protocol.StoredReport) {
	if r.Summary, r.SummaryRedacted = v.Text(ctx, domain.RunID(r.RunID), r.Summary); r.SummaryRedacted {
		r.NextAction, r.Body = "", ""
	}
}

// WireMessage is WireRun on a message: what its sending session wrote, a
// report it forwards or any other mail, notice or provisional report. A
// relayed notice is what its source run wrote.
func (v *Reads) WireMessage(ctx context.Context, m *protocol.RunMessage) {
	from := domain.RunID(cmp.Or(m.SourceRunID, m.FromRunID))
	if m.Kind != protocol.CoordMessageKindReport {
		m.Body, m.SummaryRedacted = v.Text(ctx, from, m.Body)
		return
	}
	if m.Summary, m.SummaryRedacted = v.Text(ctx, from, m.Summary); m.SummaryRedacted {
		m.Body, m.NextAction, m.ReportBody = m.Summary, "", ""
	}
}

// WirePacket is WireRun on an evidence packet of a session whose parent is
// parent: its objective is the session's task, and its next action, facts
// and notes what the session wrote.
func (v *Reads) WirePacket(ctx context.Context, p *protocol.EvidencePacket, parent domain.RunID) {
	p.Objective, _ = v.Task(ctx, parent, p.Objective)
	line := v.Line(ctx, domain.RunID(p.RunID))
	if line == "" {
		return
	}
	if p.NextAction != "" {
		p.NextAction = line
	}
	if p.VerificationNotes != "" {
		p.VerificationNotes = line
	}
	if len(p.UnresolvedFacts) > 0 {
		p.UnresolvedFacts = []string{line}
	}
}

// Inputs is run's pending inputs as reader reads them: a carried session's
// request, whose title names the session, reads as Name, a titled request
// of its own, such as a sudo command, reads as Line, and a request its
// agent raised reads with the ids RequestID gives in place of its own.
func (v *Reads) Inputs(ctx context.Context, run domain.RunID, inputs []domain.RunInputRequest) []domain.RunInputRequest {
	if len(inputs) == 0 {
		return inputs
	}
	line := v.Line(ctx, run)
	if line == "" {
		return inputs
	}
	name := ""
	inputs = slices.Clone(inputs)
	for i, in := range inputs {
		switch in.SessionID {
		case domain.CarrySessionID:
			if name == "" {
				name = v.Name(ctx, run)
			}
			inputs[i].Title = name
			continue
		case domain.SudoSessionID:
		default:
			inputs[i].ID, inputs[i].SessionID = v.RequestID(run, in.ID), v.hiddenID(run, "session", in.SessionID)
		}
		if in.Title != "" {
			inputs[i].Title = line
		}
	}
	return inputs
}

// RequestID is the id a reader of run's line reads in place of id, which
// run's agent gave a request: the same for the same request while the
// server runs, and naming nothing of id.
func (v *Reads) RequestID(run domain.RunID, id string) string {
	return v.hiddenID(run, "request", id)
}

// OptionID is the id a reader of run's line reads in place of id, the id
// of an option of a request run's agent raised, as RequestID is.
func (v *Reads) OptionID(run domain.RunID, id string) string {
	return v.hiddenID(run, "option", id)
}

func (v *Reads) hiddenID(run domain.RunID, kind, id string) string {
	mac := hmac.New(sha256.New, v.s.idKey[:])
	mac.Write([]byte(string(run) + "\x00" + kind + "\x00" + id))
	return kind + "-" + hex.EncodeToString(mac.Sum(nil)[:12])
}

// harnessTools are the tool names a reader of the line reads in an agent
// event: Claude Code's own tools and the ACP tool kinds. Any other, such
// as an MCP server's tool, is named by what the session configured.
var harnessTools = map[string]bool{
	"Bash": true, "BashOutput": true, "Edit": true, "ExitPlanMode": true, "Glob": true, "Grep": true, "KillShell": true,
	"LS": true, "MultiEdit": true, "NotebookEdit": true, "NotebookRead": true, "Read": true, "SlashCommand": true,
	"Task": true, "TodoWrite": true, "WebFetch": true, "WebSearch": true, "Write": true,
	"read": true, "edit": true, "delete": true, "move": true, "search": true, "execute": true, "think": true,
	"fetch": true, "switch_mode": true, "other": true,
}

// agentEvent is p, an agent event of run, as a reader of its line reads
// it: the line in place of its detail, a server id in place of its tool
// use id, which still pairs a call with its result, no harness session id,
// and a tool named only when harnessTools holds it.
func (v *Reads) agentEvent(run domain.RunID, p events.AgentEventPayload, line string) events.AgentEventPayload {
	if p.Detail != "" {
		p.Detail = line
	}
	if p.ToolUseID != "" {
		p.ToolUseID = v.hiddenID(run, "tool", p.ToolUseID)
	}
	if !harnessTools[p.Tool] {
		p.Tool = ""
	}
	p.HarnessSessionID = ""
	return p
}

// agentNotes start the notes naming what a session's agent chose that a
// server wrote before it tagged them AgentNamed.
var agentNotes = []string{"allowed sudo ", "denied sudo ", "allowed automatically (Always allow, "}

// untaggedAgentNote reports whether an untagged note written at at reads
// as one naming what a session's agent chose: it starts as one of those
// did, or it was written before the server carried sessions, by a server
// that tagged none.
func (v *Reads) untaggedAgentNote(message string, at time.Time) bool {
	if slices.ContainsFunc(agentNotes, func(prefix string) bool { return strings.HasPrefix(message, prefix) }) {
		return true
	}
	return v != nil && v.s != nil && at.Before(v.s.store.CarriedSince())
}

// DomainRun is WireRun on a run as the server holds it.
func (v *Reads) DomainRun(ctx context.Context, r *domain.Run) {
	r.Reason, _ = v.Reason(ctx, r.ID, r.Reason, r.Activity)
	r.Task, _ = v.Task(ctx, r.ParentRunID, r.Task)
	r.ChildPurpose, _ = v.Task(ctx, r.ParentRunID, r.ChildPurpose)
	r.Title, _ = v.Title(ctx, r.ID, r.Title)
	r.BaseBranch = v.Base(ctx, r.ParentRunID, r.BaseBranch, r.BaseSource)
	var hidden bool
	if r.Branch, hidden = v.Branch(ctx, r.ID, r.Branch, r.BranchSource); hidden && len(r.Extras) > 0 {
		r.Extras = slices.Clone(r.Extras)
		for i := range r.Extras {
			r.Extras[i].Branch = ""
		}
	}
	if v.Line(ctx, r.ID) != "" {
		r.Model, r.RefusedModel, r.ModelError, r.Effort = "", "", "", ""
		r.WorkingBranch = ""
		if len(r.Extras) > 0 {
			r.Extras = slices.Clone(r.Extras)
			for i := range r.Extras {
				r.Extras[i].WorkingBranch = ""
			}
		}
	}
	v.Hold(ctx, r)
}

// Hold leaves r no hold for its owner where reader reads its line, so its
// StatusSince is the time of its last status change.
func (v *Reads) Hold(ctx context.Context, r *domain.Run) {
	if r.HeldSince() != nil && v.Line(ctx, r.ID) != "" {
		r.HeldForOwnerAt = nil
	}
}

// Event is ev as reader reads it: a report or a status reason a carried
// session wrote becomes the line, marked as such, and so does an activity
// detail its agent wrote, its agent's usage-limit message, its conversation
// error as ConversationError reads it, its wait (Wait) and, where the wait reads as the line, the start of a hold of its start,
// a note that names what its agent chose and its diff's text (diffRead).
// An Assistant notice about such a session reads as its carried title and
// the line. Its branch reads as Branch reads it, its agent events as
// agentEvent, its model and effort and its usage limit's session id are
// left out, and so are its paths in an overlap or a sync conflict.
func (v *Reads) Event(ctx context.Context, ev events.Event) events.Event {
	switch p := ev.Payload.(type) {
	case events.TimelinePayload:
		switch {
		case p.Kind == events.TimelineReport:
			if line := v.Line(ctx, ev.RunID); line != "" {
				p.Summary, p.NextAction, p.EvidenceRefs, p.SummaryRedacted = line, "", nil, true
				ev.Payload = p
			}
		case p.AgentNamed || p.Kind == events.TimelineNote && v.untaggedAgentNote(p.Message, ev.Time):
			p.Message, _ = v.Text(ctx, ev.RunID, p.Message)
			ev.Payload = p
		}
	case events.RunStatusPayload:
		if reason, hidden := v.Reason(ctx, ev.RunID, p.Reason, p.Activity); hidden {
			p.Reason, p.ReasonRedacted = reason, true
		}
		p.Wait = v.Wait(ctx, ev.RunID, p.Wait)
		if p.HeldSince != nil && v.Line(ctx, ev.RunID) != "" {
			p.HeldSince = nil
		}
		ev.Payload = p
	case events.RunSleepPayload:
		p.ConversationError = v.ConversationError(ctx, ev.RunID, p.ConversationError)
		ev.Payload = p
	case events.RunTitlePayload:
		if title, hidden := v.Title(ctx, ev.RunID, p.Title); hidden {
			p.Title, p.TitleRedacted = title, true
			ev.Payload = p
		}
	case events.RunInputPayload:
		p.PendingInputs = v.Inputs(ctx, ev.RunID, p.PendingInputs)
		ev.Payload = p
	case events.AgentEventPayload:
		if line := v.Line(ctx, ev.RunID); line != "" {
			ev.Payload = v.agentEvent(ev.RunID, p, line)
		}
	case events.AssistantNoticePayload:
		source := cmp.Or(p.SourceRunID, p.RunID)
		if line := v.Line(ctx, source); line != "" {
			p.Title, p.Body = v.Name(ctx, source), line
			ev.Payload = p
		}
	case events.RunModelPayload:
		if v.Line(ctx, ev.RunID) != "" {
			p.Model = ""
			ev.Payload = p
		}
	case events.RunEffortPayload:
		if v.Line(ctx, ev.RunID) != "" {
			p.Effort = ""
			ev.Payload = p
		}
	case events.RunUsageLimitPayload:
		p.Message, _ = v.Text(ctx, ev.RunID, p.Message)
		if v.Line(ctx, ev.RunID) != "" {
			p.SessionID = ""
		}
		ev.Payload = p
	case events.GitBranchPayload:
		p.Branch = v.sessionBranch(ctx, ev.RunID, p.Branch)
		ev.Payload = p
	case events.GitBranchRenamedPayload:
		// Only a name no person typed is renamed.
		p.From, _ = v.Branch(ctx, ev.RunID, p.From, "")
		p.To = v.sessionBranch(ctx, ev.RunID, p.To)
		ev.Payload = p
	case events.RunDiffPayload:
		if line := v.Line(ctx, ev.RunID); line != "" {
			ev.Payload = diffRead(p, line)
		}
	case events.OverlapPayload:
		ev.Payload = p.ScopedTo(func(peer domain.RunID) bool { return v.Line(ctx, ev.RunID) == "" && v.Line(ctx, peer) == "" })
	case events.SyncConflictPayload:
		if v.Line(ctx, cmp.Or(p.RunID, ev.RunID)) != "" {
			p.Files = []string{}
			ev.Payload = p
		}
	}
	return ev
}

// sessionBranch is branch, a name of run's branch, as Branch reads it by
// the source of run's branch; read as hidden when run cannot be read.
func (v *Reads) sessionBranch(ctx context.Context, run domain.RunID, branch string) string {
	if branch == "" || v.Line(ctx, run) == "" {
		return branch
	}
	var source domain.BranchSource
	if v.s.sessions != nil {
		if r, err := v.s.sessions.Run(ctx, run); err == nil {
			source = r.BranchSource
		}
	}
	branch, _ = v.Branch(ctx, run, branch, source)
	return branch
}

// diffRead is a diff snapshot with its paths, its head commit's subject
// and its errors read as line, and no branch its checkout switched to. Files stays an empty list, which the
// dashboard reads as a snapshot with no changed file.
func diffRead(p events.RunDiffPayload, line string) events.RunDiffPayload {
	p.Files, p.LeftOut, p.WorkingBranch = []events.FileDiffStat{}, nil, ""
	if p.HeadSubject != "" {
		p.HeadSubject = line
	}
	if p.NotCurrent != nil {
		c := *p.NotCurrent
		if c.Error != "" {
			c.Error = line
		}
		if c.Reported != "" {
			c.Reported = line
		}
		p.NotCurrent = &c
	}
	return p
}
