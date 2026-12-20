package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type summarizer func(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error

var actSummaries = map[string]summarizer{
	protocol.MethodRunRelaunch: resumeEnded,
	protocol.MethodRunResume:   resumeOpen,
	protocol.MethodRunClose:    (*Server).summarizeClose,
	protocol.MethodRunDiscard:  (*Server).summarizeDiscard,
	protocol.MethodRunModeSwitch: runSummary(func(p protocol.RunModeSwitchParams, _ protocol.Run) string {
		if p.Mode == "acp" {
			return "Switch %s to Enhanced mode"
		}
		return "Switch %s to Standard mode"
	}),
	protocol.MethodRunProtect: runSummary(func(p protocol.RunProtectParams, _ protocol.Run) string {
		if p.Protected {
			return "Protect %s from cleanup"
		}
		return "Stop protecting %s from cleanup"
	}),
	protocol.MethodRunArchive: runSummary(func(p protocol.RunArchiveParams, _ protocol.Run) string {
		if p.Archived {
			return "Archive %s"
		}
		return "Restore %s from the archive"
	}),
	protocol.MethodRunPause: runSummary(func(protocol.RunIDParams, protocol.Run) string {
		return "Pause %s"
	}),
	protocol.MethodRunHandoff:        (*Server).summarizeHandoff,
	protocol.MethodRunPRCreate:       (*Server).summarizePRCreate,
	protocol.MethodRunPRMerge:        (*Server).summarizePRMerge,
	protocol.MethodMemoryAdd:         (*Server).summarizeMemoryAdd,
	protocol.MethodMemoryPin:         (*Server).summarizeMemoryPin,
	protocol.MethodMemoryUnpin:       (*Server).summarizeMemoryUnpin,
	protocol.MethodAssistantForget:   (*Server).summarizeForget,
	protocol.MethodAssistantRemember: (*Server).summarizeRemember,
	protocol.MethodWatchDelete:       (*Server).summarizeWatchDelete,
	protocol.MethodLaunchDefaultsSet: (*Server).summarizeLaunchDefaults,
	protocol.MethodRunReview:         (*Server).summarizeReview,
}

type runParams interface {
	protocol.RunIDParams | protocol.RunResumeParams | protocol.RunCloseParams | protocol.RunModeSwitchParams | protocol.RunProtectParams | protocol.RunArchiveParams
}

// runSummary is the card of a method on one run: verb is what it does, with
// %s where the run goes.
func runSummary[P runParams](verb func(P, protocol.Run) string) summarizer {
	return func(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
		p, err := protocol.DecodeParams[P](req.Params)
		if err != nil {
			return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": " + err.Error()}
		}
		id, _ := protocol.DecodeParams[protocol.RunIDParams](req.Params)
		if id.RunID == "" {
			return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": run_id is required"}
		}
		run, rpcErr := s.ownedRun(ctx, id.RunID, c)
		if rpcErr != nil {
			return rpcErr
		}
		c.Summary = fmt.Sprintf(verb(p, run), fmt.Sprintf("session %s (%q)", id.RunID, runLabel(run))) + ownedBy(c)
		return nil
	}
}

// resumeOpen is the card of run.resume, which on an ended session is the
// card of run.relaunch.
var resumeOpen = runSummary(func(p protocol.RunResumeParams, run protocol.Run) string {
	switch {
	case domain.RunStatus(run.Status).Terminal():
		return endedVerb(p, run)
	case noSandbox(run):
		return "Resume %s in a new sandbox"
	}
	return "Resume %s"
})

// resumeEnded is the card of run.relaunch, which reopens an ended session.
var resumeEnded = runSummary(endedVerb)

func endedVerb(p protocol.RunResumeParams, run protocol.Run) string {
	verb := "Resume ended %s"
	if run.Mode == string(domain.LaunchHeadless) {
		verb += " as a Standard session"
	}
	if p.Detach {
		verb += " on its own, reporting to no parent session"
	}
	if p.Login != "" {
		verb += fmt.Sprintf(" on the login %q", truncate(p.Login))
	}
	return verb
}

var closeVerb = runSummary(func(p protocol.RunCloseParams, _ protocol.Run) string {
	if p.Outcome == "merged" {
		return "Close %s as merged"
	}
	return "Close %s as abandoned"
})

// summarizeClose names on the card what run.close_check says the close
// affects, so the person approving it sees what the dashboard would show.
func (s *Server) summarizeClose(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	if perr := closeVerb(s, ctx, req, c); perr != nil {
		return perr
	}
	p, _ := protocol.DecodeParams[protocol.RunCloseParams](req.Params)
	var res protocol.RunCloseCheckResult
	perr := s.call(ctx, protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{p.RunID}, Outcome: p.Outcome}, &res)
	switch {
	case perr != nil:
	case len(res.Runs) != 1:
		perr = &protocol.Error{Code: protocol.CodeInternal, Message: fmt.Sprintf("run.close_check answered for %d sessions, want 1", len(res.Runs))}
	default:
		perr = res.Runs[0].Error
	}
	if perr != nil {
		c.Summary += "; what closing affects could not be read: " + perr.Message
		return nil
	}
	details := make([]string, len(res.Runs[0].Warnings))
	for i, w := range res.Runs[0].Warnings {
		details[i] = w.Detail
		if w.Subsession != "" {
			details[i] = "subsession " + w.Subsession + ": " + w.Detail
		}
	}
	if len(details) > 0 {
		c.Summary += ". Before closing: " + strings.Join(details, "; ")
	}
	return nil
}

// summarizeDiscard names on the card what run.discard deletes for good:
// each unpublished branch's work, as the session's page lists it. A session
// with none listed is refused before any card.
func (s *Server) summarizeDiscard(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.RunIDParams](req.Params)
	if err != nil || p.RunID == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": run_id is required"}
	}
	run, rpcErr := s.ownedRun(ctx, p.RunID, c)
	if rpcErr != nil {
		return rpcErr
	}
	if len(run.PublishRefusals) == 0 {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %s has no kept checkout to discard", req.Method, p.RunID)}
	}
	lost := make([]string, len(run.PublishRefusals))
	for i, r := range run.PublishRefusals {
		lost[i] = fmt.Sprintf("branch %s: %q", truncate(r.Branch), truncate(cmp.Or(r.Error, "commit "+r.Head+", which the branch does not hold")))
	}
	c.Summary = fmt.Sprintf("Delete the checkout Cloudfield keeps for session %s (%q)%s, and what only it holds: %s", p.RunID, runLabel(run), ownedBy(c), strings.Join(lost, "; "))
	return nil
}

func (s *Server) summarizeHandoff(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.RunHandoffParams](req.Params)
	if err != nil || p.RunID == "" || p.ToMemberID == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": run_id and to_member_id are required"}
	}
	run, rpcErr := s.ownedRun(ctx, p.RunID, c)
	if rpcErr != nil {
		return rpcErr
	}
	to, rpcErr := s.memberName(ctx, p.ToMemberID)
	if rpcErr != nil {
		return rpcErr
	}
	c.Summary = fmt.Sprintf("Hand session %s (%q)%s to %s (%s), who then owns it", p.RunID, runLabel(run), commaAfter(ownedBy(c)), to, truncate(p.ToMemberID))
	return nil
}

func (s *Server) memberName(ctx context.Context, member string) (string, *protocol.Error) {
	var members protocol.MemberListResult
	if rpcErr := s.call(ctx, protocol.MethodMemberList, nil, &members); rpcErr != nil {
		return "", rpcErr
	}
	for _, m := range members.Members {
		if m.ID == member && m.DisplayName != "" {
			return truncate(m.DisplayName), nil
		}
	}
	return member, nil
}

func (s *Server) summarizePRCreate(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.RunPRCreateParams](req.Params)
	if err != nil || p.RunID == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": run_id is required"}
	}
	run, rpcErr := s.ownedRun(ctx, p.RunID, c)
	if rpcErr != nil {
		return rpcErr
	}
	kind := "a pull request"
	if p.Draft {
		kind = "a draft pull request"
	}
	into := "the workspace's base branch"
	if p.Target.Repository != "" || p.Target.BaseBranch != "" {
		into = fmt.Sprintf("%s on %s", truncate(p.Target.BaseBranch), truncate(p.Target.Repository))
	}
	repo := ""
	if p.Repo != "" {
		repo = fmt.Sprintf(" (repo %s)", truncate(p.Repo))
	}
	c.Summary = fmt.Sprintf("Open %s from session %s (%q)%s%s, branch %s at %.7s, into %s: %q", kind, p.RunID, runLabel(run), ownedBy(c), repo,
		truncate(p.Expected.Branch), p.Expected.Head, into, truncate(p.Title))
	return nil
}

// summarizePRMerge counts what GitHub reports could block the merge, so the
// member decides with the checks and reviews in view.
func (s *Server) summarizePRMerge(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.RunPRMergeParams](req.Params)
	if err != nil || p.RunID == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": run_id is required"}
	}
	run, rpcErr := s.ownedRun(ctx, p.RunID, c)
	if rpcErr != nil {
		return rpcErr
	}
	var fb protocol.RunPRFeedbackResult
	if rpcErr := s.call(ctx, protocol.MethodRunPRFeedback, protocol.RunPRFeedbackParams{RunID: p.RunID, Repo: p.Repo, Limit: 30}, &fb); rpcErr != nil {
		return rpcErr
	}
	pr := "its pull request"
	if p.Repository != "" {
		pr = fmt.Sprintf("%s#%d", truncate(p.Repository), p.Number)
	}
	b := fb.Blockers()
	blockers := fmt.Sprintf("GitHub reports %d failing checks, %d pending checks and %d reviewers requesting changes", b.FailingChecks, b.PendingChecks, b.ChangesRequested)
	if b.Partial {
		blockers = fmt.Sprintf("GitHub reports at least %d failing checks, %d pending checks and %d reviewers requesting changes; its feedback was cut off", b.FailingChecks, b.PendingChecks, b.ChangesRequested)
	}
	if fb.Error != "" {
		blockers = "GitHub's checks and reviews could not be read: " + truncate(fb.Error)
	}
	c.Summary = fmt.Sprintf("Merge (%s) %s of session %s (%q)%s at %.7s into %s; %s", cmp.Or(p.Method, "default"), pr, p.RunID, runLabel(run), commaAfter(ownedBy(c)),
		p.ExpectedHead, cmp.Or(truncate(p.ExpectedBase), "its base"), blockers)
	return nil
}

func (s *Server) note(ctx context.Context, req protocol.Request) (protocol.MemoryItem, *protocol.Error) {
	p, err := protocol.DecodeParams[protocol.MemoryShowParams](req.Params)
	if err != nil || p.WorkspaceID == "" || p.ID == "" {
		return protocol.MemoryItem{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": workspace_id and id are required"}
	}
	var shown protocol.MemoryShowResult
	if rpcErr := s.call(ctx, protocol.MethodMemoryShow, protocol.MemoryShowParams{WorkspaceID: p.WorkspaceID, ID: p.ID}, &shown); rpcErr != nil {
		return protocol.MemoryItem{}, rpcErr
	}
	return shown.Item, nil
}

func (s *Server) summarizeMemoryPin(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	item, rpcErr := s.note(ctx, req)
	if rpcErr != nil {
		return rpcErr
	}
	p, _ := protocol.DecodeParams[protocol.MemoryPinParams](req.Params)
	c.Summary = fmt.Sprintf("Pin, into new sessions' briefs, note %s (%s)%s: %q", item.ID, item.Kind, forWhom(cmp.Or(p.Scope, item.Scope)), truncate(cmp.Or(item.Title, item.Body)))
	return nil
}

// summarizeMemoryUnpin names whose briefs lose the note: a member pin is
// one member's, a workspace pin everyone's.
func (s *Server) summarizeMemoryUnpin(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	item, rpcErr := s.note(ctx, req)
	if rpcErr != nil {
		return rpcErr
	}
	pinned := ", which is not pinned"
	switch {
	case item.PinnedAt == nil:
	case item.Scope != protocol.MemoryScopeMember:
		pinned = fmt.Sprintf(", taking it out of everyone's briefs (pinned by %s)", truncate(cmp.Or(item.PinnedByName, item.PinnedBy)))
	case item.PinnedBy == s.Member:
		pinned = ", taking it out of your briefs"
	default:
		pinned = fmt.Sprintf(", taking it out of %s's briefs", truncate(cmp.Or(item.PinnedByName, item.PinnedBy)))
	}
	c.Summary = fmt.Sprintf("Unpin note %s (%s)%s: %q", item.ID, item.Kind, pinned, truncate(cmp.Or(item.Title, item.Body)))
	return nil
}

func (s *Server) summarizeMemoryAdd(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.MemoryAddParams](req.Params)
	if err != nil || p.WorkspaceID == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": workspace_id is required"}
	}
	var ws protocol.WorkspaceGetResult
	if rpcErr := s.call(ctx, protocol.MethodWorkspaceGet, protocol.WorkspaceGetParams{WorkspaceID: p.WorkspaceID}, &ws); rpcErr != nil {
		return rpcErr
	}
	c.Summary = fmt.Sprintf("Remember a %s in %s%s: %q", p.Kind, ws.Workspace.Name, forWhom(p.Scope), truncate(p.Text))
	if p.Pin {
		c.Summary += ", pinned into new sessions' briefs"
	}
	if p.Supersedes != "" {
		var old protocol.MemoryShowResult
		if rpcErr := s.call(ctx, protocol.MethodMemoryShow, protocol.MemoryShowParams{WorkspaceID: p.WorkspaceID, ID: p.Supersedes}, &old); rpcErr != nil {
			return rpcErr
		}
		c.Summary += fmt.Sprintf(", replacing note %s (%q)", truncate(p.Supersedes), truncate(cmp.Or(old.Item.Title, old.Item.Body)))
		if old.Item.PinnedAt != nil {
			c.Summary += " and moving its pin"
		}
	}
	return nil
}

func (s *Server) summarizeWatchDelete(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.WatchIDParams](req.Params)
	if err != nil || p.WatchID == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": watch_id is required"}
	}
	var got protocol.WatchGetResult
	if rpcErr := s.call(ctx, protocol.MethodWatchGet, p, &got); rpcErr != nil {
		return rpcErr
	}
	w := got.Watch
	kind := w.Target.Kind
	if kind == protocol.WatchTargetRun {
		kind = "session"
	}
	notices := "its " + strconv.Itoa(len(got.Notifications))
	// watch.get returns only the newest WatchNotificationsMax notices.
	if len(got.Notifications) >= protocol.WatchNotificationsMax {
		notices = "at least " + strconv.Itoa(len(got.Notifications))
	}
	c.Summary = fmt.Sprintf("Delete your watch %s on %s %q (%s) and %s notices", w.ID, kind, truncate(w.TargetTitle), strings.Join(w.Conditions, ", "), notices)
	return nil
}

func commaAfter(clause string) string {
	if clause == "" {
		return ""
	}
	return clause + ","
}

func forWhom(scope string) string {
	if scope == protocol.MemoryScopeMember {
		return " for you only"
	}
	return " for everyone"
}

// summarizeForget shows the exact text the member would forget.
func (s *Server) summarizeForget(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.PreferenceIDParams](req.Params)
	if err != nil || p.ID == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": id is required"}
	}
	var pref protocol.AssistantPreference
	if rpcErr := s.call(ctx, protocol.MethodAssistantPreferenceShow, p, &pref); rpcErr != nil {
		return rpcErr
	}
	c.Summary, c.Shown = fmt.Sprintf("Forget your preference %s: %q", p.ID, pref.Text), pref.UpdatedAt
	return nil
}

// summarizeRemember shows the exact text an approved card saves, and the
// workspace it saves it for.
func (s *Server) summarizeRemember(_ context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.AssistantRememberCard](req.Params)
	if err != nil || p.Text == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": text is required"}
	}
	where := "for all workspaces"
	if p.WorkspaceID != "" {
		where = "for workspace " + p.WorkspaceID
	}
	c.Summary = fmt.Sprintf("Save your preference %s: %q", where, p.Text)
	if p.Replaces != "" {
		c.Summary += ", replacing preference " + p.Replaces
	}
	return nil
}

// summarizeLaunchDefaults spells out every choice the save replaces the
// member's saved ones with, naming accounts by their owners.
func (s *Server) summarizeLaunchDefaults(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.LaunchDefaultsSetParams](req.Params)
	if err != nil {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": " + err.Error()}
	}
	if p.Defaults == nil {
		c.Summary = "Clear your saved launch choices, so launches start from Cloudfield's own defaults"
		return nil
	}
	var members protocol.MemberListResult
	if rpcErr := s.call(ctx, protocol.MethodMemberList, nil, &members); rpcErr != nil {
		return rpcErr
	}
	account := func(id string) string {
		if id == "" || id == s.Member {
			return "your own account"
		}
		name := id
		for _, m := range members.Members {
			if m.ID == id && m.DisplayName != "" {
				name = m.DisplayName
			}
		}
		return fmt.Sprintf("%s's (%s) account", truncate(name), truncate(id))
	}
	d := p.Defaults
	choices := []string{"launch on " + account(d.AccountMemberID)}
	if d.Agent != "" {
		choices = append(choices, "start with "+truncate(d.Agent))
	}
	for _, name := range slices.Sorted(maps.Keys(d.Agents)) {
		a := d.Agents[name]
		mode, model := "its default mode", "its default model"
		if a.Mode != "" {
			mode = truncate(a.Mode) + " mode"
		}
		if a.Model != "" {
			model = "model " + truncate(a.Model)
		}
		choices = append(choices, fmt.Sprintf("run %s in %s with %s", truncate(name), mode, model))
	}
	if f := d.Fallback; f != nil {
		switch f.Policy {
		case protocol.FallbackOff:
			choices = append(choices, "never move to another account when usage runs out")
		case protocol.FallbackOrdered:
			order := make([]string, len(f.Order))
			for i, id := range f.Order {
				order[i] = account(id)
			}
			choices = append(choices, "when usage runs out, move only to "+strings.Join(order, ", then "))
		case protocol.FallbackAutomatic:
			choices = append(choices, "when usage runs out, move to any account you may launch on")
		default:
			choices = append(choices, fmt.Sprintf("fallback policy %q", truncate(f.Policy)))
		}
	}
	c.Summary = "Replace your saved launch choices: " + strings.Join(choices, "; ")
	return nil
}

const unreadableWatch = "Watch (unreadable parameters)"

// ReversibleSummary names a reversible call on run, owned by owner when
// that is another member, as the conversation records it.
func ReversibleSummary(method string, params json.RawMessage, run, owner string) string {
	switch method {
	case protocol.MethodWatchCreate:
		p, err := protocol.DecodeParams[protocol.WatchCreateParams](params)
		if err != nil {
			return unreadableWatch
		}
		t := p.Target
		var target string
		switch {
		case t.Kind == protocol.WatchTargetRun && t.RunID != "":
			target = "session " + t.RunID
		case t.Kind == protocol.WatchTargetPR && t.Repo != "":
			target = fmt.Sprintf("pull request %s#%d", t.Repo, t.Number)
		default:
			raw, _ := json.Marshal(t)
			target = "target " + string(raw)
		}
		conditions := "its default conditions"
		if len(p.Conditions) > 0 {
			conditions = strings.Join(p.Conditions, ", ")
		}
		return fmt.Sprintf("Watch %s for %s", target, conditions)
	case protocol.MethodWatchUpdate:
		p, err := protocol.DecodeParams[protocol.WatchUpdateParams](params)
		if err != nil || p.WatchID == "" {
			return unreadableWatch
		}
		switch {
		case p.Paused == nil || len(p.Conditions) > 0 || p.ExpiresAt != "" || p.Label != nil:
			return "Change watch " + p.WatchID
		case *p.Paused:
			return "Pause watch " + p.WatchID
		}
		return "Resume watch " + p.WatchID
	}
	verb := "Pause"
	if method == protocol.MethodRunResume {
		verb = "Resume"
	}
	if owner != "" {
		return fmt.Sprintf("%s session %s, owned by %s", verb, run, owner)
	}
	return verb + " session " + run
}
