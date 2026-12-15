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
	protocol.MethodRunRelease:          {secretscreen.Shape{Params: protocol.RunReleaseParams{}}, releaseCard, sessionFacts(releaseFacts)},
	protocol.MethodRunWaitCancel:       {secretscreen.Shape{Params: protocol.RunWaitCancelParams{}, Fields: []string{"wait.id", "wait.state", "wait.outcome"}}, waitCard, sessionFacts(waitFact)},
	protocol.MethodLaunchWaitingCancel: {secretscreen.Shape{Params: protocol.LaunchWaitingCancelParams{}, Fields: []string{"id", "state", "refusal"}}, launchCard, launchFacts},
	protocol.MethodRunConversation:     {secretscreen.Shape{Params: protocol.RunConversationParams{}, Fields: []string{"opened"}}, conversationCard, sessionFacts(conversationFact)},
	protocol.MethodRunChildrenAllow:    {secretscreen.Shape{Params: protocol.RunChildrenAllowParams{}, Fields: []string{"children"}}, subsessionsCard, sessionFacts(childrenFact)},
	protocol.MethodRunRepublish:        {secretscreen.Shape{Params: protocol.RunRepublishParams{}, Fields: republishFields}, republishCard, sessionFacts(republishFact)},
}

// republishFields are publish-again's result rows without git's error and
// the note quoting it, which a commit hook can write.
var republishFields = []string{"publish_refusals[].branch", "publish_refusals[].outcome", "publish_refusals[].head", "publish_refusals[].size",
	"publish_refusals[].bound", "publish_refusals[].command", "publish_refusals[].retry", "publish_refusals[].retry_reason", "publish_refusals[].kept"}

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
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Owned by", Value: c.OtherOwner})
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
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Controlled by", Value: name})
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
	switch {
	case run.Mode == string(domain.LaunchTUI):
		return card, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %[2]s is a Standard session, where the model and effort change only inside the agent's own terminal: "+
			"run cloudfield attach %[2]s and change them there", req.Method, run.ID)}
	case !run.ACP:
		return card, &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("%s: session %s does not run its agent over ACP", req.Method, run.ID)}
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
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Asleep since", Value: *run.AsleepSince})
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
	if run.Sandbox == nil || run.Sandbox.State == protocol.SandboxNone || run.Sandbox.Instance == "" {
		return card, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %s has no sandbox to free", req.Method, run.ID)}
	}
	c.Params, _ = json.Marshal(protocol.RunReleaseParams{RunID: run.ID, Sandbox: run.Sandbox.Instance})
	card.Title, card.Confirm = "Free the sandbox", "Free the sandbox"
	card.Lost = "Its running processes and terminals stop."
	card.Lines = append(card.Lines,
		protocol.DailyLine{Label: "Freed", Value: "the sandbox, its running processes and terminals"},
		protocol.DailyLine{Label: "Kept", Value: "the session, its checkout, branch and conversation"},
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
	var whole protocol.LaunchWaitingListResult
	if rpcErr = s.call(ctx, protocol.MethodLaunchWaitingList, protocol.LaunchWaitingListParams{ID: in.ID, WholeTask: true}, &whole); rpcErr != nil {
		return protocol.DailyCard{}, rpcErr
	}
	if len(whole.Waiting) != 1 {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeInternal, Message: fmt.Sprintf("%s: launch %s's task could not be read whole", req.Method, in.ID)}
	}
	in.Task = whole.Waiting[0].Task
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

// waitingLaunch reads the launch a launch.waiting.cancel names from the
// member's own list, which holds none of another member's.
func (s *Server) waitingLaunch(ctx context.Context, req protocol.Request) (protocol.LaunchWaiting, *protocol.Error) {
	p, err := protocol.DecodeParams[protocol.LaunchWaitingCancelParams](req.Params)
	if err != nil || p.ID == "" {
		return protocol.LaunchWaiting{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": id is required"}
	}
	var list protocol.LaunchWaitingListResult
	if rpcErr := s.call(ctx, protocol.MethodLaunchWaitingList, protocol.LaunchWaitingListParams{}, &list); rpcErr != nil {
		return protocol.LaunchWaiting{}, rpcErr
	}
	for _, in := range list.Waiting {
		if in.ID == p.ID {
			return in, nil
		}
	}
	return protocol.LaunchWaiting{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf(
		"%s: you have no waiting launch %s; the Assistant cancels only your own waiting launches", req.Method, p.ID)}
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
	denied := func(msg string) (protocol.DailyCard, *protocol.Error) {
		return card, &protocol.Error{Code: protocol.CodeDenied, Message: req.Method + ": " + msg}
	}
	switch {
	case c.OtherMember && p.Children != domain.ChildrenOff:
		return denied(protocol.ChildrenOthersOffOnly)
	case p.Children == domain.ChildrenOn:
		return denied(protocol.ChildrenOnByHand)
	}
	now := cmp.Or(run.Children, "the owner's setting")
	if !c.OtherMember {
		var mine protocol.ChildSettings
		if rpcErr = s.call(ctx, protocol.MethodChildSettings, protocol.ChildSettingsParams{}, &mine); rpcErr != nil {
			return card, rpcErr
		}
		if p.Children == "" && mine.Enabled {
			return denied(protocol.ChildrenDefaultOnByHand)
		}
		if run.Children == "" {
			now = map[bool]string{true: "on, as your setting is", false: "off, as your setting is"}[mine.Enabled]
		}
	}
	after := domain.ChildrenOff
	card.Title, card.Confirm = "Turn subsessions off", "Turn off"
	if p.Children == "" {
		after = "off, as your setting is"
		card.Title, card.Confirm = "Follow your subsession setting", "Follow the setting"
	}
	card.Lines = append(card.Lines, protocol.DailyLine{Label: "Now", Value: now}, protocol.DailyLine{Label: "After", Value: after})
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
		owner, rpcErr := s.pinnedMember(ctx, run.MemberID)
		if rpcErr != nil {
			return nil, rpcErr
		}
		controller := "nobody"
		if run.ControllerMemberID != "" {
			if controller, rpcErr = s.pinnedMember(ctx, run.ControllerMemberID); rpcErr != nil {
				return nil, rpcErr
			}
		}
		return append([]protocol.DailyFact{{Name: "owner", Label: "Owner", Value: owner}, {Name: "controller", Label: "In control", Value: controller}},
			extra(run, params)...), nil
	}
}

// pinnedMember is member as a fact pins it: you, or their name and member
// id, since two members may share a name.
func (s *Server) pinnedMember(ctx context.Context, member string) (string, *protocol.Error) {
	name, rpcErr := s.whoIs(ctx, member)
	if rpcErr != nil || member == s.Member {
		return name, rpcErr
	}
	return name + " (" + member + ")", nil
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
	asleep := protocol.DailyFact{Name: "asleep", Label: "Sleep state", Value: "awake"}
	if at := deref(run.AsleepSince); at != "" {
		asleep.Label, asleep.Value = "Asleep since", at
	}
	return []protocol.DailyFact{{Name: "status", Label: "Status", Value: run.Status}, asleep, {Name: "sandbox", Label: "Sandbox", Value: sandbox}}
}

// releaseFacts pin what sleepFacts do, with the sandbox's state and the
// time the session fell asleep in one fact so the card shows the state
// once, and the sandbox's instance, which the release compares again under
// its own lock.
func releaseFacts(run protocol.Run, _ json.RawMessage) []protocol.DailyFact {
	state, instance := "unknown", "none"
	if run.Sandbox != nil {
		state, instance = run.Sandbox.State, cmp.Or(run.Sandbox.Instance, instance)
	}
	switch at := deref(run.AsleepSince); {
	case at == "":
	case state == protocol.SandboxAsleep:
		state = "asleep since " + at
	default:
		state += ", session asleep since " + at
	}
	return []protocol.DailyFact{{Name: "status", Label: "Status", Value: run.Status}, {Name: "sandbox", Label: "Sandbox", Value: state},
		{Name: "sandbox_instance", Label: "Sandbox instance", Value: instance}}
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
		rows = append(rows, []string{r.Branch, cardCommit(r.Head), try})
	}
	if tried == 0 {
		return card, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %s has no branch this try would publish: %s", req.Method, run.ID, republishRows(run.PublishRefusals))}
	}
	if protocol.RepublishCommits(run.PublishRefusals) {
		return card, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
			"%s: session %s has a failed commit, and publishing again from a card publishes only commits already made; use Publish again in the dashboard, or cloudfield republish %s", req.Method, run.ID, run.ID)}
	}
	c.Params, _ = json.Marshal(protocol.RunRepublishParams{RunID: run.ID, Branches: protocol.RepublishBranches(run.PublishRefusals)})
	card.Title, card.Confirm = "Publish branches again", "Publish again"
	card.Lines = append(card.Lines,
		protocol.DailyLine{Label: "Effect", Value: fmt.Sprintf("Runs the hourly try now, for at most %d minutes.", int(protocol.RunRepublishTimeout.Minutes()))},
		protocol.DailyLine{Label: "Commits", Value: republishNoCommit})
	card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyTable, Label: "Branches", Rows: rows}
	return card, nil
}

const republishNoCommit = "None: only the heads listed are published, and nothing runs if they changed."

// republishRows is a session's unpublished branches as its republish card
// pins them.
func republishRows(refusals []protocol.PublishRefusal) string {
	if len(refusals) == 0 {
		return "none"
	}
	rows := make([]string, len(refusals))
	for i, r := range refusals {
		rows[i] = fmt.Sprintf("%s at %s (%s, retry %v)", r.Branch, cardCommit(r.Head), r.Outcome, r.Retry)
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
