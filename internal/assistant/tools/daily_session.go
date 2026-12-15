package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

// sessionAction is one action of the Assistant's session control: what
// its call takes and returns, the card it shows and the facts it pins.
type sessionAction struct {
	shape secretscreen.Shape
	card  func(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) (protocol.DailyCard, *protocol.Error)
	facts factReader
}

var sessionActions = map[string]sessionAction{
	protocol.MethodRunInterrupt:        {secretscreen.Shape{Params: protocol.RunInterruptParams{}}, interruptCard, sessionFacts(turnFact)},
	protocol.MethodRunOptionSet:        {secretscreen.Shape{Params: protocol.RunOptionSetParams{}, Fields: []string{"model", "effort"}}, modelCard, sessionFacts(modelFacts)},
	protocol.MethodRunWake:             {secretscreen.Shape{Params: protocol.RunIDParams{}}, wakeCard, sessionFacts(sleepFacts)},
	protocol.MethodRunRelease:          {secretscreen.Shape{Params: protocol.RunIDParams{}}, releaseCard, sessionFacts(sleepFacts)},
	protocol.MethodRunWaitCancel:       {secretscreen.Shape{Params: protocol.RunWaitCancelParams{}, Fields: []string{"wait.id", "wait.state", "wait.outcome"}}, waitCard, sessionFacts(waitFact)},
	protocol.MethodLaunchWaitingCancel: {secretscreen.Shape{Params: protocol.LaunchWaitingCancelParams{}, Fields: []string{"id", "state", "refusal"}}, launchCard, launchFacts},
	protocol.MethodRunConversation:     {secretscreen.Shape{Params: protocol.RunConversationParams{}, Fields: []string{"opened"}}, conversationCard, sessionFacts(conversationFact)},
	protocol.MethodRunChildrenAllow:    {secretscreen.Shape{Params: protocol.RunChildrenAllowParams{}, Fields: []string{"children"}}, subsessionsCard, sessionFacts(childrenFact)},
	protocol.MethodRunRepublish:        {secretscreen.Shape{Params: protocol.RunIDParams{}, Fields: []string{"publish_refusals"}}, republishCard, sessionFacts(republishFact)},
}

func init() {
	for method, a := range sessionActions {
		accessTiers[method], fields[method], dailyMethods[method], dailyFacts[method] = tierConfirmed, a.shape, true, a.facts
		actSummaries[method] = func(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
			card, rpcErr := a.card(s, ctx, req, c)
			if rpcErr != nil {
				return rpcErr
			}
			return s.dailyCard(ctx, protocol.Request{Method: req.Method, Params: c.Params}, c, card)
		}
	}
}

// maxSessionValue bounds a model or effort a card shows, whole.
const maxSessionValue = 120

// controlTheirs is, by method, what another member's control makes theirs:
// the Assistant holds no control, so these are refused before any card.
var controlTheirs = map[string]string{
	protocol.MethodRunInterrupt: "the turn is theirs to interrupt",
	protocol.MethodRunOptionSet: "its model and effort are theirs to change",
	protocol.MethodRunRelease:   "its sandbox is theirs to release",
}

// sessionTarget reads the session runID names for method's card: the card
// names its owner when it is another member's, and the member in control.
func (s *Server) sessionTarget(ctx context.Context, method, runID string, c *protocol.AssistantConfirmation) (protocol.Run, protocol.DailyCard, *protocol.Error) {
	if runID == "" {
		return protocol.Run{}, protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: method + ": run_id is required"}
	}
	run, rpcErr := s.ownedRun(ctx, runID, c)
	if rpcErr != nil {
		return protocol.Run{}, protocol.DailyCard{}, rpcErr
	}
	card := protocol.DailyCard{Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: run.ID, Label: cardLabel(runLabel(run))}}
	if c.OtherMember {
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Owner", Value: "Owned by " + c.OtherOwner + "."})
	}
	if run.ControllerMemberID != "" && run.ControllerMemberID != s.Member {
		name, rpcErr := s.whoIs(ctx, run.ControllerMemberID)
		if rpcErr != nil {
			return protocol.Run{}, protocol.DailyCard{}, rpcErr
		}
		if theirs, ok := controlTheirs[method]; ok {
			return protocol.Run{}, protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
				"%s: %s controls session %s, so %s; ask them, or take control in the dashboard", method, name, run.ID, theirs)}
		}
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Control", Value: "Controlled by " + name + "."})
	}
	return run, card, nil
}

// cardLabel is text cut to a card's target label.
func cardLabel(text string) string {
	if utf8.RuneCountInString(text) <= maxSummaryText {
		return text
	}
	return string([]rune(text)[:maxSummaryText-1]) + "…"
}

// whoIs names member on a card: you, or their display name.
func (s *Server) whoIs(ctx context.Context, member string) (string, *protocol.Error) {
	if member == s.Member {
		return "you", nil
	}
	return s.memberName(ctx, member)
}

func runIDOf(params json.RawMessage) string {
	p, _ := protocol.DecodeParams[protocol.RunIDParams](params)
	return p.RunID
}

func interruptCard(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) (protocol.DailyCard, *protocol.Error) {
	p, err := protocol.DecodeParams[protocol.RunInterruptParams](req.Params)
	if err != nil {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": " + err.Error()}
	}
	run, card, rpcErr := s.sessionTarget(ctx, req.Method, p.RunID, c)
	if rpcErr != nil {
		return card, rpcErr
	}
	if run.TurnStartedAt == nil {
		return card, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %s is in no turn; there is nothing to stop", req.Method, run.ID)}
	}
	p.Turn = *run.TurnStartedAt
	c.Params, _ = json.Marshal(p)
	card.Title, card.Confirm = "Stop the current turn", "Stop the turn"
	card.Lines = append(card.Lines,
		protocol.DailyLine{Label: "Turn", Value: "Started " + p.Turn},
		protocol.DailyLine{Label: "Effect", Value: "Its agent stops what it is doing and waits for your next message."})
	return card, nil
}

func modelCard(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) (protocol.DailyCard, *protocol.Error) {
	p, err := protocol.DecodeParams[protocol.RunOptionSetParams](req.Params)
	if err != nil {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": " + err.Error()}
	}
	if p.Model == "" && p.Effort == "" {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": model or effort is required"}
	}
	for _, f := range []struct{ name, value string }{{"model", p.Model}, {"effort", p.Effort}} {
		if n := utf8.RuneCountInString(f.value); n > maxSessionValue {
			return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("%s: %s is %d characters; the limit is %d", req.Method, f.name, n, maxSessionValue)}
		}
	}
	run, card, rpcErr := s.sessionTarget(ctx, req.Method, p.RunID, c)
	if rpcErr != nil {
		return card, rpcErr
	}
	change := func(before, after string) string {
		if after == "" {
			return "unchanged"
		}
		return cmp.Or(before, "default") + " → " + after
	}
	card.Title, card.Confirm = "Change model and effort", "Change"
	card.Lines = append(card.Lines,
		protocol.DailyLine{Label: "Model", Value: change(run.Model, p.Model)},
		protocol.DailyLine{Label: "Effort", Value: change(run.Effort, p.Effort)},
		protocol.DailyLine{Label: "Effect", Value: "The agent may report a value under another name; the session's page shows what it took."})
	return card, nil
}

func wakeCard(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) (protocol.DailyCard, *protocol.Error) {
	run, card, rpcErr := s.sessionTarget(ctx, req.Method, runIDOf(req.Params), c)
	if rpcErr != nil {
		return card, rpcErr
	}
	card.Title, card.Confirm = "Wake session", "Wake"
	switch {
	case domain.RunStatus(run.Status).Terminal():
		return card, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %s has ended; resume it instead", req.Method, run.ID)}
	case noSandbox(run):
		account, rpcErr := s.whoIs(ctx, cmp.Or(run.AccountMemberID, run.MemberID))
		if rpcErr != nil {
			return card, rpcErr
		}
		if account == "you" {
			account = "your account"
		} else {
			account = AccountOf(account)
		}
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Sandbox", Value: "No sandbox: a new one starts on " + account + "."})
	case run.AsleepSince != nil:
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Asleep", Value: "Asleep since " + *run.AsleepSince})
	default:
		return card, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %s is awake; there is nothing to wake", req.Method, run.ID)}
	}
	return card, nil
}

func releaseCard(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) (protocol.DailyCard, *protocol.Error) {
	run, card, rpcErr := s.sessionTarget(ctx, req.Method, runIDOf(req.Params), c)
	if rpcErr != nil {
		return card, rpcErr
	}
	if run.Sandbox != nil && run.Sandbox.State == protocol.SandboxNone {
		return card, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %s has no sandbox to free", req.Method, run.ID)}
	}
	card.Title, card.Confirm = "Free the sandbox", "Free the sandbox"
	card.Lost = "Its running processes and terminals stop."
	card.Lines = append(card.Lines,
		protocol.DailyLine{Label: "Freed", Value: "Freed: the sandbox, its running processes and terminals."},
		protocol.DailyLine{Label: "Kept", Value: "Kept: the session, its checkout, branch and conversation."},
		protocol.DailyLine{Label: "Then", Value: "Resume starts a new sandbox."})
	return card, nil
}

func waitCard(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) (protocol.DailyCard, *protocol.Error) {
	p, err := protocol.DecodeParams[protocol.RunWaitCancelParams](req.Params)
	if err != nil || p.WaitID == "" {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": run_id and wait_id are required"}
	}
	run, card, rpcErr := s.sessionTarget(ctx, req.Method, p.RunID, c)
	if rpcErr != nil {
		return card, rpcErr
	}
	w, rpcErr := pendingWait(req.Method, run, p.WaitID)
	if rpcErr != nil {
		return card, rpcErr
	}
	card.Title, card.Confirm = "Cancel a wait", "Cancel the wait"
	card.Lines = append(card.Lines,
		protocol.DailyLine{Label: "Waits for", Value: w.Spec},
		protocol.DailyLine{Label: "Effect", Value: "The session's wait returns cancelled."})
	return card, nil
}

func pendingWait(method string, run protocol.Run, id string) (protocol.WaitCondition, *protocol.Error) {
	for _, w := range run.WaitConditions {
		if w.ID != id {
			continue
		}
		if w.State != protocol.WaitPending {
			return w, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: wait %s of session %s is %s, not pending", method, id, run.ID, w.State)}
		}
		return w, nil
	}
	return protocol.WaitCondition{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: session %s has no wait %s", method, run.ID, id)}
}

func launchCard(s *Server, ctx context.Context, req protocol.Request, _ *protocol.AssistantConfirmation) (protocol.DailyCard, *protocol.Error) {
	in, rpcErr := s.waitingLaunch(ctx, req)
	if rpcErr != nil {
		return protocol.DailyCard{}, rpcErr
	}
	if !waitingLaunchOpen(in.State) {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: launch %s is %s, not waiting", req.Method, in.ID, in.State)}
	}
	ws, rpcErr := s.workspaceName(ctx, in.WorkspaceID)
	if rpcErr != nil {
		return protocol.DailyCard{}, rpcErr
	}
	return protocol.DailyCard{
		Title:   "Cancel a waiting launch",
		Confirm: "Cancel the launch",
		Target:  protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: in.ID, Label: cardLabel(firstLine(in.Task))},
		Lines: []protocol.DailyLine{
			{Label: "Workspace", Value: ws},
			{Label: "Agent", Value: in.Harness},
			{Label: "Waiting since", Value: in.CreatedAt},
		},
		Body: &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Task", Text: in.Task},
	}, nil
}

// waitingLaunch reads the launch a launch.waiting.cancel names, as its
// member's own list shows it.
func (s *Server) waitingLaunch(ctx context.Context, req protocol.Request) (protocol.LaunchWaiting, *protocol.Error) {
	p, err := protocol.DecodeParams[protocol.LaunchWaitingCancelParams](req.Params)
	if err != nil || p.ID == "" {
		return protocol.LaunchWaiting{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": id is required"}
	}
	var list protocol.LaunchWaitingListResult
	if rpcErr := s.call(ctx, protocol.MethodLaunchWaitingList, protocol.LaunchWaitingListParams{ID: p.ID}, &list); rpcErr != nil {
		return protocol.LaunchWaiting{}, rpcErr
	}
	if len(list.Waiting) != 1 {
		return protocol.LaunchWaiting{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: no waiting launch %s", req.Method, p.ID)}
	}
	return list.Waiting[0], nil
}

func conversationCard(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) (protocol.DailyCard, *protocol.Error) {
	p, err := protocol.DecodeParams[protocol.RunConversationParams](req.Params)
	if err != nil || p.Action != protocol.RunConversationRetry && p.Action != protocol.RunConversationNew {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + `: action must be "retry" or "new"`}
	}
	run, card, rpcErr := s.sessionTarget(ctx, req.Method, p.RunID, c)
	if rpcErr != nil {
		return card, rpcErr
	}
	standard := run.Mode == string(domain.LaunchTUI)
	if standard && run.ControllerMemberID != "" && run.ControllerMemberID != s.Member {
		name, rpcErr := s.whoIs(ctx, run.ControllerMemberID)
		if rpcErr != nil {
			return card, rpcErr
		}
		return card, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
			"%s: %s controls session %s, so the shell in its agent's terminal is theirs to end; ask them, or take control in the dashboard", req.Method, name, run.ID)}
	}
	if run.ConversationError == "" {
		return card, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %s has its conversation open; there is nothing to retry or replace", req.Method, run.ID)}
	}
	effect := "Restores the conversation the session recorded."
	card.Title, card.Confirm = "Retry the conversation", "Retry"
	if p.Action == protocol.RunConversationNew {
		card.Title, card.Confirm, effect = "Start a new conversation", "Start a new conversation", "Replaces it with a new conversation that starts with a brief of the old one. The sandbox is not touched."
		card.Lost = "The old conversation is replaced."
	}
	if standard {
		effect = "Starts the agent in place of the shell in its terminal."
	}
	card.Lines = append(card.Lines,
		protocol.DailyLine{Label: "Error", Value: run.ConversationError},
		protocol.DailyLine{Label: "Effect", Value: effect})
	return card, nil
}

func subsessionsCard(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) (protocol.DailyCard, *protocol.Error) {
	p, err := protocol.DecodeParams[protocol.RunChildrenAllowParams](req.Params)
	if err != nil || p.Children != domain.ChildrenOn && p.Children != domain.ChildrenOff && p.Children != "" {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("%s: children must be %q, %q or empty", req.Method, domain.ChildrenOn, domain.ChildrenOff)}
	}
	run, card, rpcErr := s.sessionTarget(ctx, req.Method, p.RunID, c)
	if rpcErr != nil {
		return card, rpcErr
	}
	if p.Children == domain.ChildrenOn && c.OtherMember {
		return card, &protocol.Error{Code: protocol.CodeDenied, Message: req.Method + ": only the session's owner can allow its subsessions, since they spend the owner's accounts"}
	}
	setting := func(v string) string { return cmp.Or(v, "the owner's setting") }
	card.Lines = append(card.Lines,
		protocol.DailyLine{Label: "Now", Value: setting(run.Children)},
		protocol.DailyLine{Label: "After", Value: setting(p.Children)})
	switch p.Children {
	case domain.ChildrenOn:
		card.Title, card.Confirm = "Turn subsessions on", "Turn on"
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Spend", Value: "Subsessions it starts spend your accounts."})
	case domain.ChildrenOff:
		card.Title, card.Confirm = "Turn subsessions off", "Turn off"
	default:
		card.Title, card.Confirm = "Follow your subsession setting", "Follow the setting"
		if c.OtherMember {
			card.Title = "Follow the owner's subsession setting"
		}
	}
	return card, nil
}

// sessionFacts reads the facts every session card pins, its owner and the
// member in control, and then extra's.
func sessionFacts(extra func(run protocol.Run, params json.RawMessage) []protocol.DailyFact) factReader {
	return func(s *Server, ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error) {
		raw, _ := json.Marshal(protocol.RunIDParams{RunID: runIDOf(params)})
		run, rpcErr := s.getRun(ctx, raw)
		if rpcErr != nil {
			return nil, rpcErr
		}
		owner, rpcErr := s.whoIs(ctx, run.MemberID)
		if rpcErr != nil {
			return nil, rpcErr
		}
		controller := "nobody"
		if run.ControllerMemberID != "" {
			if controller, rpcErr = s.whoIs(ctx, run.ControllerMemberID); rpcErr != nil {
				return nil, rpcErr
			}
		}
		return append([]protocol.DailyFact{{Name: "owner", Label: "Owner", Value: owner}, {Name: "controller", Label: "In control", Value: controller}},
			extra(run, params)...), nil
	}
}

func turnFact(run protocol.Run, _ json.RawMessage) []protocol.DailyFact {
	return []protocol.DailyFact{{Name: "turn", Label: "Current turn", Value: cmp.Or(deref(run.TurnStartedAt), "none")}}
}

func modelFacts(run protocol.Run, _ json.RawMessage) []protocol.DailyFact {
	return []protocol.DailyFact{{Name: "model", Label: "Model", Value: cmp.Or(run.Model, "default")}, {Name: "effort", Label: "Effort", Value: cmp.Or(run.Effort, "default")}}
}

func sleepFacts(run protocol.Run, _ json.RawMessage) []protocol.DailyFact {
	sandbox := "unknown"
	if run.Sandbox != nil {
		sandbox = run.Sandbox.State
	}
	return []protocol.DailyFact{{Name: "status", Label: "Status", Value: run.Status}, {Name: "asleep", Label: "Asleep since", Value: cmp.Or(deref(run.AsleepSince), "awake")},
		{Name: "sandbox", Label: "Sandbox", Value: sandbox}}
}

func waitFact(run protocol.Run, params json.RawMessage) []protocol.DailyFact {
	p, _ := protocol.DecodeParams[protocol.RunWaitCancelParams](params)
	state := "gone"
	for _, w := range run.WaitConditions {
		if w.ID == p.WaitID {
			state = w.State
		}
	}
	return []protocol.DailyFact{{Name: "wait", Label: "Wait", Value: state}}
}

func conversationFact(run protocol.Run, _ json.RawMessage) []protocol.DailyFact {
	return []protocol.DailyFact{{Name: "conversation_error", Label: "Conversation", Value: cmp.Or(run.ConversationError, "open")}}
}

func childrenFact(run protocol.Run, _ json.RawMessage) []protocol.DailyFact {
	return []protocol.DailyFact{{Name: "children", Label: "Subsessions", Value: cmp.Or(run.Children, "the owner's setting")}}
}

func launchFacts(s *Server, ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error) {
	in, rpcErr := s.waitingLaunch(ctx, protocol.Request{Method: protocol.MethodLaunchWaitingCancel, Params: params})
	if rpcErr != nil {
		return nil, rpcErr
	}
	state := in.State
	if waitingLaunchOpen(state) {
		state = "waiting"
	}
	return []protocol.DailyFact{{Name: "launch", Label: "Launch", Value: state}}, nil
}

// waitingLaunchOpen reports a launch still waiting for room: between two
// tries, or in one.
func waitingLaunchOpen(state string) bool { return state == "waiting" || state == "starting" }

func republishCard(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) (protocol.DailyCard, *protocol.Error) {
	run, card, rpcErr := s.sessionTarget(ctx, req.Method, runIDOf(req.Params), c)
	if rpcErr != nil {
		return card, rpcErr
	}
	if !domain.RunStatus(run.Status).Terminal() {
		return card, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %s is %s; its branches are published again once it has ended", req.Method, run.ID, run.Status)}
	}
	rows := [][]string{{"Branch", "Head", "This try"}}
	var tried int
	for _, r := range run.PublishRefusals {
		try := "will be tried"
		if r.Retry {
			tried++
		} else {
			try = "not tried: " + cmp.Or(r.RetryReason, r.Outcome)
		}
		rows = append(rows, []string{r.Branch, r.Head, try})
	}
	if tried == 0 {
		return card, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %s has no branch this try would publish: %s", req.Method, run.ID, republishRows(run.PublishRefusals))}
	}
	card.Title, card.Confirm = "Publish branches again", "Publish again"
	card.Lines = append(card.Lines, protocol.DailyLine{Label: "Effect", Value: fmt.Sprintf("Runs the hourly try now, for at most %d minutes.", int(protocol.RunRepublishTimeout.Minutes()))})
	card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyTable, Label: "Branches", Rows: rows}
	return card, nil
}

// republishRows is a session's unpublished branches as its republish card
// pins them.
func republishRows(refusals []protocol.PublishRefusal) string {
	if len(refusals) == 0 {
		return "none"
	}
	rows := make([]string, len(refusals))
	for i, r := range refusals {
		rows[i] = fmt.Sprintf("%s at %s (%s, retry %v)", r.Branch, r.Head, r.Outcome, r.Retry)
	}
	return strings.Join(rows, "; ")
}

func republishFact(run protocol.Run, _ json.RawMessage) []protocol.DailyFact {
	return []protocol.DailyFact{{Name: "publish_refusals", Label: "Unpublished branches", Value: republishRows(run.PublishRefusals)}}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
