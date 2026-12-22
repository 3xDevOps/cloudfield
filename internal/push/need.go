package push

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// These mirror the scheduler's reasons: acp*Reason in
// internal/scheduler/acp_turn.go, reported*Reason in
// internal/scheduler/reported.go, usageLimitReason in
// internal/scheduler/usage_fallback.go, waitBrokenReasonPrefix in
// internal/scheduler/wait.go, and the blocked and needs-input prefixes.
// The labels are the dashboard's (web/src/lib/needs-you.ts).
var disconnects = []struct{ prefix, label string }{
	{"enhanced session failed: open the agent conversation: restore conversation ", "Conversation not restored: restore conversation "},
	{"enhanced session failed: ", "Enhanced could not start: "},
	{"enhanced session ended: ", "Agent disconnected: "},
}

const (
	needsInputPrefix = "needs input: "
	usageLimitPrefix = "Usage limit reached on "
	turnFailedPrefix = "enhanced turn failed: "
	interrupted      = "turn interrupted"
	turnEndedPrefix  = "turn ended: "
	waitBrokenPrefix = "wait broken: "
	reportedFailure  = "agent reported failure"
	finishedBody     = "Finished: review the result"

	// fallbackTitleRunes matches fallbackLabelLength in web/src/lib/status.ts.
	fallbackTitleRunes = 120
	// maxBodyRunes keeps a notification inside one push message whatever an
	// agent put in its reason.
	maxBodyRunes = 240
)

// need is one reason a run waits on member. key identifies the standing
// state, so the same one is announced once. since is when the run entered a
// standing need, zero for a request. answer is the id of the request a
// request need waits on.
type need struct {
	key     string
	body    string
	urgency string
	since   time.Time
	answer  string
	member  domain.MemberID
	// digest sends it in the member's digest even when their level pushes
	// a need at once.
	digest bool
	// url is the dashboard path a click opens, empty for the run.
	url string
	// question is the id of the question a question need asks, and
	// request the request a request need waits on.
	question string
	request  *domain.RunInputRequest
	// due is the earliest the need is announced, zero for at once.
	due time.Time
	// began is when the standing key names began, zero for since: a held
	// start's own, where since is the first hold's.
	began time.Time
	// stamp, set for a need whose telling the store keeps, records it told
	// at a time, before it is handed on; told is whether it was, by this
	// server or one before it. quietUntil holds it back until then.
	stamp      func(ctx context.Context, at time.Time) error
	told       bool
	quietUntil time.Time
}

// loopingDefaults is how many of a run's questions may take their default
// in an hour before its next ones go to the digest, so a session that
// keeps asking while nobody answers cannot keep waking a phone.
const loopingDefaults = 2

// loopingWithdrawals is how many of a run's questions its session may
// withdraw in an hour before its next ones go to the digest, so a session
// that asks and withdraws cannot keep waking a phone either.
const loopingWithdrawals = 3

var questionRank = map[string]int{protocol.QuestionUrgencyBlocking: 0, protocol.QuestionUrgencySoon: 1, protocol.QuestionUrgencyFYI: 2}

// asked is what run's questions make of its needs, while run's workspace
// has the questions setting on. A needs-input status whose report filed
// a question that is still open goes to that question's recipient, and to
// nobody when no member may answer it. With no other need, or a finished
// run's notice, each open question is its recipient's need, the most
// urgent first and the oldest of those first. An fyi question goes to the
// digest, and so does any question of a run whose questions took their
// default loopingDefaults times, or were withdrawn loopingWithdrawals
// times, in the last hour.
func (s *Service) asked(ctx context.Context, run *domain.Run, needs []*need) ([]*need, error) {
	var n *need
	if len(needs) > 0 {
		n = needs[0]
	}
	inputStatus := n != nil && strings.HasPrefix(n.key, "status:") && strings.HasPrefix(run.Reason, needsInputPrefix)
	if n != nil && !inputStatus && !strings.HasPrefix(n.key, "finished:") {
		return needs, nil
	}
	recipient, on, err := s.questionRecipient(ctx, run)
	if err != nil || !on {
		return needs, err
	}
	asked, err := s.store.RunQuestions(ctx, []domain.RunID{run.ID}, s.now().Add(-time.Hour))
	if err != nil {
		return nil, err
	}
	defaulted, input := 0, false
	var open []*store.Question
	for _, q := range asked {
		switch {
		case q.State == protocol.QuestionDefaulted:
			defaulted++
		case q.Source == store.QuestionFromNeedsInput:
			input = true
		default:
			open = append(open, q)
		}
	}
	if inputStatus {
		if !input {
			return needs, nil
		}
		if recipient == "" {
			return nil, nil
		}
		n.member = recipient
		return needs, nil
	}
	if len(open) == 0 || recipient == "" {
		return needs, nil
	}
	withdrawn, err := s.store.WithdrawnQuestions(ctx, run.ID, s.now().Add(-time.Hour))
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(open, func(a, b *store.Question) int { return cmp.Compare(questionRank[a.Urgency], questionRank[b.Urgency]) })
	out := make([]*need, 0, len(open))
	for _, q := range open {
		out = append(out, &need{key: "question:" + q.ID, body: clip("Asks you: "+q.Text, maxBodyRunes), urgency: urgencyHigh, since: q.CreatedAt,
			member: recipient, url: QuestionLink(q.ID), question: q.ID, digest: q.Urgency == protocol.QuestionUrgencyFYI || defaulted >= loopingDefaults || withdrawn >= loopingWithdrawals})
	}
	return out, nil
}

// questionRecipient is the member run's questions go to as question.answer
// admits them: the member in control of run while one is, else its owner,
// with Steer on it; empty when that member may not answer. on is false
// while run's workspace has the questions setting off.
func (s *Service) questionRecipient(ctx context.Context, run *domain.Run) (recipient domain.MemberID, on bool, err error) {
	ws, err := s.store.GetWorkspace(ctx, run.WorkspaceID)
	if errors.Is(err, store.ErrNotFound) {
		return "", false, nil
	}
	if err != nil || !ws.Questions {
		return "", false, err
	}
	recipient = run.MemberID
	if s.control != nil {
		if holder, held := s.control.Status(string(run.ID)); held {
			recipient = holder.MemberID
		}
	}
	m, err := s.store.GetMember(ctx, recipient)
	if errors.Is(err, store.ErrNotFound) {
		return "", true, nil
	}
	if err != nil {
		return "", true, err
	}
	target := permissions.Target{Workspace: run.WorkspaceID, Extra: run.ExtraWorkspaces(), Owner: run.MemberID, Protected: run.Protected, SteerOthers: ws.SteerOthers}
	if permissions.Check(permissions.Steer, permissions.ActorOf(m), target) != nil {
		return "", true, nil
	}
	return recipient, true, nil
}

// stillAsks reports whether question id of run is open and still member's
// to answer: a queued question notification holds on that, not on being
// the run's foremost need.
func (s *Service) stillAsks(ctx context.Context, run *domain.Run, id string, member domain.MemberID) (bool, error) {
	recipient, on, err := s.questionRecipient(ctx, run)
	if err != nil || !on || recipient != member {
		return false, err
	}
	asked, err := s.store.RunQuestions(ctx, []domain.RunID{run.ID}, s.now())
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(asked, func(q *store.Question) bool { return q.ID == id && q.State == protocol.QuestionOpen }), nil
}

// QuestionLink is the dashboard path that opens Needs you at question id.
func QuestionLink(id string) string { return "/?page=needs-you&id=" + url.QueryEscape(id) }

// RequestLink is the dashboard path that opens Needs you at carry request
// id, where it is answered.
func RequestLink(id string) string { return "/?page=needs-you&request=" + url.QueryEscape(id) }

// needOf is the foremost of needsOf.
func needOf(run *domain.Run, inputs []domain.RunInputRequest, held bool) *need {
	if needs := needsOf(run, inputs, held); len(needs) > 0 {
		return needs[0]
	}
	return nil
}

// needsOf is the owner's rows of the dashboard's Needs you table
// (web/src/lib/needs-you.ts), in its order, from what the server knows about
// the run alone: each of the agent's requests, else its status.
func needsOf(run *domain.Run, inputs []domain.RunInputRequest, held bool) []*need {
	if held {
		return nil
	}
	background := run.Mode == domain.LaunchHeadless
	inputs = withoutCarry(inputs)
	var needs []*need
	for i := range inputs {
		if inputs[i].SessionID == domain.SudoSessionID {
			needs = append(needs, &need{key: inputKey(&inputs[i]), body: "Permission requested", urgency: urgencyHigh, answer: inputs[i].ID, request: &inputs[i]})
		}
	}
	for _, request := range agentInputs(inputs, "permission") {
		body := inTerminal(run, "Permission")
		if run.ACP {
			body = "Permission requested"
		}
		needs = append(needs, &need{key: inputKey(request), body: body, urgency: urgencyHigh, answer: request.ID, request: request})
	}
	if !background {
		for _, request := range agentInputs(inputs, "question", "form", "extension_ui") {
			body := inTerminal(run, "Question")
			if run.ACP {
				body = "Question from the agent"
			}
			needs = append(needs, &need{key: inputKey(request), body: body, urgency: urgencyHigh, answer: request.ID, request: request})
		}
	}
	if len(needs) > 0 {
		return needs
	}
	body := statusBody(run)
	if body == "" {
		if n := finishedOf(run); n != nil {
			return []*need{n}
		}
		return nil
	}
	n := &need{key: "status:" + run.NeedKey(), body: clip(body, maxBodyRunes), urgency: urgencyHigh}
	if since := run.StatusSince(); since != nil {
		n.since = *since
	}
	if run.StatusChangedAt != nil {
		n.began = *run.StatusChangedAt
	}
	return []*need{n}
}

// inTerminal words a request run's terminal takes the answer to, or why that
// terminal ended.
func inTerminal(run *domain.Run, request string) string {
	if strings.HasPrefix(run.Reason, domain.TerminalFailedReasonPrefix) {
		return clip(run.Reason, maxBodyRunes)
	}
	return request + ": answer in the terminal"
}

// finishedOf announces a success ready for review once and quietly: it asks
// nothing of the member, so it is not a need. One put off for later is not
// announced again.
func finishedOf(run *domain.Run) *need {
	if run.Review != domain.ReviewReady || !run.AwaitsReview(false) {
		return nil
	}
	n := &need{key: "finished:" + run.NeedKey(), body: finishedBody, urgency: urgencyNormal}
	if at := run.ReviewSince(); at != nil {
		n.since = *at
	}
	return n
}

func AttentionBody(run *domain.Run) string {
	return clip(statusBody(run), maxBodyRunes)
}

// statusBody announces a run only when it needs a member
// (domain.Run.NeedsAttention) or failed with a result nobody has seen.
// Waiting and working never do; a reported success is finishedOf's.
func statusBody(run *domain.Run) string {
	if run.ParkedOn(domain.AgentNotRunningReasonPrefix) {
		return "Agent not running: " + strings.TrimPrefix(run.Reason, domain.AgentNotRunningReasonPrefix)
	}
	if !run.NeedsAttention(false) {
		if rest, ok := refusedChild(run); ok {
			return rest
		}
		if run.OutcomeHeld() || !run.OutcomeUnseen || run.Status != domain.RunFailed {
			return ""
		}
		return "Failed, review the result"
	}
	if strings.HasPrefix(run.Reason, domain.GuestStoppedReasonPrefix) {
		return run.Reason
	}
	if rest, ok := strings.CutPrefix(run.Reason, domain.SandboxNotStartedReasonPrefix); ok {
		return "Sandbox did not start: " + rest
	}
	switch run.Activity {
	case domain.ActivityNeedsYou:
		if rest, ok := strings.CutPrefix(run.Reason, domain.BlockedReasonPrefix); ok {
			return "Blocked: " + rest
		}
		if rest, ok := strings.CutPrefix(run.Reason, needsInputPrefix); ok {
			return rest
		}
		if strings.HasPrefix(run.Reason, usageLimitPrefix) || strings.HasPrefix(run.Reason, domain.TerminalFailedReasonPrefix) {
			return run.Reason
		}
		if run.Reason == interrupted {
			return "Turn interrupted, send a message to continue"
		}
		if rest, ok := strings.CutPrefix(run.Reason, turnEndedPrefix); ok {
			return "Turn ended (" + rest + "), send a message to continue"
		}
		if strings.HasPrefix(run.Reason, domain.BehindTurnReasonPrefix) && strings.HasSuffix(run.Reason, domain.InterruptOrWait) {
			return run.Reason
		}
		if rest, ok := strings.CutPrefix(run.Reason, waitBrokenPrefix); ok {
			if strings.HasSuffix(rest, domain.LegacyInterruptOrWait) || strings.HasSuffix(rest, domain.MergeOrQueueIt) {
				return "Stalled: " + rest
			}
			return "Wait broken, send a message to continue: " + rest
		}
		return "Waiting for your reply"
	case domain.ActivityDisconnected:
		for _, d := range disconnects {
			if rest, ok := strings.CutPrefix(run.Reason, d.prefix); ok {
				return d.label + rest
			}
		}
		return "Agent disconnected"
	}
	if rest, ok := strings.CutPrefix(run.Reason, turnFailedPrefix); ok {
		return "Turn failed: " + rest
	}
	if run.Reason != reportedFailure {
		return "Agent failed"
	}
	return "Agent reported failure, review the result"
}

// refusedChild is the refusal of a subsession its carried parent's launch
// could not start, while nobody has opened or archived it.
func refusedChild(run *domain.Run) (string, bool) {
	rest, ok := strings.CutPrefix(run.Reason, "provisioning: ")
	return rest, ok && strings.HasPrefix(rest, domain.CarriedParentReasonPrefix) && run.Status == domain.RunFailed &&
		run.FinishUnopened && run.ArchivedAt == nil
}

// agentInputs is the agent's own requests among inputs of one of kinds, in
// their order.
func agentInputs(inputs []domain.RunInputRequest, kinds ...string) []*domain.RunInputRequest {
	var out []*domain.RunInputRequest
	for i := range inputs {
		if inputs[i].SessionID != domain.SudoSessionID && slices.Contains(kinds, inputs[i].Kind) {
			out = append(out, &inputs[i])
		}
	}
	return out
}

func inputKey(request *domain.RunInputRequest) string {
	return "input:" + request.SessionID + "|" + request.Kind + "|" + request.ID
}

// RunTitle names a run the way the dashboard does (runLabel in
// web/src/lib/status.ts): its title, else the first line of its task.
func RunTitle(run *domain.Run) string {
	if title := strings.TrimSpace(run.Title); title != "" {
		return clip(title, fallbackTitleRunes)
	}
	for line := range strings.Lines(run.Task) {
		if line = strings.TrimSpace(line); line != "" {
			return clip(line, fallbackTitleRunes)
		}
	}
	return "Untitled session"
}

func clip(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return strings.TrimRight(string(runes[:limit]), " ") + "…"
}
