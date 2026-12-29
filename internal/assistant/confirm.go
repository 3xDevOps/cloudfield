package assistant

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	// suggestAfter is how many cards approved by hand in a row make the
	// dashboard suggest auto-approval.
	suggestAfter = 3
	firstSnooze  = 7 * 24 * time.Hour
	secondSnooze = 30 * 24 * time.Hour
)

// autoApprovable reports whether auto-approval may pass c: a listed method
// that does not act on another member's run, and not a launch only a card
// passes while assistant-actions is on.
func (s *Service) autoApprovable(c protocol.AssistantConfirmation) bool {
	return !c.OtherMember && slices.Contains(grant.RuleMethods, c.Method) && (!s.cfg.Actions || !grant.LaunchNeedsCard(c.Method, c.Params))
}

func settingsOf(st store.AssistantSettings) protocol.AssistantSettings {
	suggest := !st.AutoApprove && !st.NoSuggest && st.Approvals >= suggestAfter && st.RuleStreak < suggestAfter && !time.Now().Before(st.SnoozedUntil)
	return protocol.AssistantSettings{AutoApprove: st.AutoApprove, SuggestAutoApprove: suggest, SuggestionOff: st.NoSuggest, ShareView: st.ShareView,
		PreferencesEnabled: st.PreferencesEnabled, ApprovalChosen: st.ApprovalChosen, Model: st.Model, ModelAgent: st.ModelAgent, UseAssistant: !st.Off,
		MemoryHistory: st.MemoryHistory}
}

// approver passes a confirmed call at once when the member's grant covers
// it (grant.Decide), or else one of their approval rules covers it, or they
// turned auto-approval on and the call is one it covers, or else raises a
// card. Grants, rules and the setting are read from the store on every
// call, so a change applies to the live session. A card from a turn the
// member may be watching keeps the call waiting until it is decided or
// expires; one from a connector turn parks, and the call returns at once.
// A call that stops waiting leaves its card open, and approving it later
// runs the call on the server (runParked). A call no running turn vouches
// for parks or is refused, and no rule or auto-approval passes it. A passed call is in the transcript before it
// runs; one that cannot be recorded does not run.
func (s *Service) approver(m *member) func(context.Context, protocol.AssistantConfirmation) error {
	return func(ctx context.Context, c protocol.AssistantConfirmation) error {
		conv := m.conversation()
		origin, entry := m.turn()
		if b, ok := boundOneOff(ctx); ok {
			origin, entry = b.Origin, ""
		}
		if origin.Door == protocol.AssistantDoorWake {
			return s.wakeGate(ctx, m, &c, origin)
		}
		var passed bool
		// In a connector turn, nothing its grant's scopes, as they are now,
		// do not cover passes without a card: neither a rule nor
		// auto-approval.
		origin, err := s.liveOrigin(ctx, m.id, origin)
		if err != nil {
			slog.Warn("assistant: no pass for a call of a connector turn", "member", m.id, "method", c.Method, "error", err)
			origin.Scopes, err = nil, nil
		}
		turn := origin.ForGrant(entry != "")
		d, derr := s.authority(ctx, grant.Call{Origin: turn, Member: m.id, Method: c.Method,
			Params: c.Params, Confirmed: true, OtherMember: c.OtherMember})
		if d.Kind == grant.CardOnly {
			c.NotAlone = d.NotAlone
		}
		d = s.privateReadGate(ctx, m, &c, d)
		if derr != nil {
			slog.Warn("assistant: no grant decision, so no grant passes the call", "member", m.id, "method", c.Method, "error", derr)
		}
		if d.Held {
			c.Held = d.Reason
		}
		// The narrowing gate runs after the grant decision and before any
		// gate that passes a call; a refusal stays a refusal.
		var asked *narrowed
		if d.Kind != grant.Refuse && c.PrivateRead == "" {
			asked = s.narrowing(ctx, m, &c)
		}
		if asked != nil {
			c.Rule = nil
			c.AskedBy = &asked.AssistantAskedBy
		}
		// In a conversation that read outside text, or whose level makes the
		// call ask first, that text may drive the call, so neither a grant,
		// a rule nor auto-approval passes it.
		marked := d.Kind != grant.Refuse && (c.LevelNote != "" || s.outsideRead(ctx, m))
		switch {
		case asked != nil, marked:
		case d.Kind == grant.Pass:
			passed, err = s.approveByGrant(ctx, conv, m, c, turn, d, entry)
		case d.Kind == grant.Rules:
			passed, err = s.approveByRule(ctx, conv, m, &c, entry)
			if !passed && err == nil {
				passed, err = s.autoApprove(ctx, conv, m, c, entry)
			}
		case d.Kind == grant.Refuse:
			err = &protocol.Error{Code: protocol.CodeDenied, Message: c.Method + " was not run: " + d.Reason}
		}
		if passed {
			return nil
		}
		var answer chan error
		var generation int64
		if err == nil {
			answer, generation, err = s.raise(ctx, m, &c, origin, origin.parks() || d.Kind == grant.Park)
		}
		if err == nil {
			if cerr := s.countNarrowed(context.WithoutCancel(ctx), m, asked); cerr != nil {
				slog.Warn("assistant: count a rule's match", "member", m.id, "rule", asked.RuleID, "error", cerr)
			}
		}
		if err == nil && entry != "" {
			// A card its turn's entry does not list cannot be found from it,
			// so it does not stay open.
			if err = s.cfg.Store.AddAssistantQueueCard(context.WithoutCancel(ctx), m.id, entry, c.ID); err != nil {
				err = errors.Join(fmt.Errorf("record the card on its queued prompt: %w", err), s.withdraw(context.WithoutCancel(ctx), m, c.ID, errSessionEnded))
			}
		}
		if err == nil && answer == nil {
			return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(parkedText, c.ID)}
		}
		if err != nil {
			a := newAction(c)
			a.DecidedAt = time.Now().UTC()
			a.Outcome, a.FinishedAt, a.Error = protocol.AssistantActionFailed, a.DecidedAt, err.Error()
			if nerr := s.noteOutcome(conv, m, a, err.Error()); nerr != nil {
				err = errors.Join(err, fmt.Errorf("record the failed action: %w", nerr))
			}
			return err
		}
		// A call that stops waiting leaves its card open; an approval that
		// came first then runs on the server. The wait outlasts the card's
		// expiry only while the expiry is being written.
		stopWaiting := func(why error) error {
			if answered, decision := m.confirms.leave(c.ID, answer); answered && decision == nil {
				s.spawn(func() { s.runParked(m, c.ID, nil) })
			}
			return why
		}
		deadline := time.NewTimer(time.Until(c.ExpiresAt) + time.Minute)
		defer deadline.Stop()
		select {
		case err = <-answer:
			if err == nil && ctx.Err() != nil {
				// Approved as the caller left: nobody reads this call's result.
				s.spawn(func() { s.runParked(m, c.ID, nil) })
				return ctx.Err()
			}
		case <-ctx.Done():
			return stopWaiting(ctx.Err())
		case <-deadline.C:
			return stopWaiting(errExpired)
		}
		if err != nil {
			return err
		}
		a := newAction(c)
		a.ConfirmationID, a.DecidedAt = c.ID, time.Now().UTC()
		claimed, err := s.claim(context.WithoutCancel(ctx), m, Card{AssistantConfirmation: c, Generation: generation}, a)
		if err == nil && !claimed {
			err = fmt.Errorf("card %s is no longer approved", c.ID)
		}
		// A pause, resume or review card reads the session's owner, sandbox
		// or reported success, a daily card its facts, and an answer's the
		// question's version, which can change while it waits. A daily card is checked as it was stored, the card
		// the person approved.
		if err == nil && (rereads(c.Method) || tools.Rechecks(c) || c.Method == protocol.MethodQuestionAnswer && s.cfg.Actions) {
			approved, rpcErr := c, (*protocol.Error)(nil)
			if tools.Rechecks(c) {
				stored, readErr := s.Card(context.WithoutCancel(ctx), m.id, c.ID)
				if readErr != nil {
					rpcErr = &protocol.Error{Code: protocol.CodeInternal, Message: "Nothing was run: " + readErr.Error()}
				}
				approved = stored.AssistantConfirmation
			}
			if rpcErr == nil {
				rpcErr = unchanged(context.WithoutCancel(ctx), s.toolServer(m), approved)
			}
			if rpcErr != nil {
				a.Outcome, a.Error, a.FinishedAt = protocol.AssistantActionFailed, rpcErr.Message, time.Now().UTC()
				a.Again = tools.FactChanged(rpcErr)
				if nerr := s.noteOutcome(conv, m, a, rpcErr.Message); nerr != nil {
					slog.Warn("assistant: record the approved card's failure", "member", m.id, "card", c.ID, "error", nerr)
				}
				return rpcErr
			}
		}
		if err == nil {
			slog.Info("assistant approval", "member", m.id, "method", c.Method, "action", a.ID, "auto", false)
			a.Outcome, a.Approval = protocol.AssistantActionApproved, "card"
			if err = s.noteAction(ctx, conv, m, a, c.Method+" passed after you approved its card."); err != nil {
				err = fmt.Errorf("record the approval: %w", err)
				a.Outcome, a.Approval, a.Error, a.FinishedAt = protocol.AssistantActionFailed, "", err.Error(), time.Now().UTC()
				err = errors.Join(err, s.finishCard(m, a))
			}
		}
		if err != nil {
			return err
		}
		m.actions.hold(conv, a, c.Params, c.Shown, nil, entry)
		return nil
	}
}

// refusal is the outcome of a call that did not pass with err: the member's
// answer, or a failure to read or count the approval.
func refusal(err error) string {
	switch {
	case errors.Is(err, errDeclined):
		return protocol.AssistantActionDeclined
	case errors.Is(err, errExpired):
		return protocol.AssistantActionExpired
	case errors.Is(err, errSessionEnded):
		return protocol.AssistantActionWithdrawn
	}
	return protocol.AssistantActionFailed
}

// countApproval counts a card auto-approval would have passed toward the
// suggestion to turn it on, and the cards of one rule key in a row toward
// highlighting that rule instead; a decline, expiry or withdrawal of any
// card starts both counts over.
func (s *Service) countApproval(ctx context.Context, m *member, c protocol.AssistantConfirmation, approved bool) error {
	if approved && !s.autoApprovable(c) {
		return nil
	}
	m.settings.Lock()
	defer m.settings.Unlock()
	st, err := s.cfg.Store.AssistantSettings(ctx, m.id)
	if err != nil {
		return err
	}
	key := ruleStreakKey(c.Rule)
	// ApproveAlways saves the card's rule and starts the counts over; this
	// count may run after it, and must not count the card again.
	var saved bool
	if approved && key != "" {
		rules, rerr := s.cfg.Store.AssistantRules(ctx, m.id)
		if rerr != nil {
			return rerr
		}
		saved = slices.ContainsFunc(rules, func(r store.AssistantRule) bool { return r.Key == store.AssistantRuleKey(c.Rule.Key) })
	}
	switch {
	case saved:
		st.Approvals, st.RuleStreakKey, st.RuleStreak = 0, "", 0
	case approved:
		st.Approvals++
		switch key {
		case "":
			st.RuleStreakKey, st.RuleStreak = "", 0
		case st.RuleStreakKey:
			st.RuleStreak++
		default:
			st.RuleStreakKey, st.RuleStreak = key, 1
		}
	case st.Approvals == 0 && st.RuleStreak == 0:
		return nil
	default:
		st.Approvals, st.RuleStreakKey, st.RuleStreak = 0, "", 0
	}
	if err = s.cfg.Store.PutAssistantSettings(ctx, m.id, st); err != nil {
		return err
	}
	m.notify()
	return nil
}

// autoApprove passes c, noted in conv, when the member turned auto-approval
// on and c is one it covers. It holds m.settings throughout, so a change to
// the setting falls wholly before or after it.
func (s *Service) autoApprove(ctx, conv context.Context, m *member, c protocol.AssistantConfirmation, entry string) (bool, error) {
	m.settings.Lock()
	defer m.settings.Unlock()
	st, err := s.cfg.Store.AssistantSettings(ctx, m.id)
	if err != nil {
		return false, fmt.Errorf("read the auto-approval setting: %w", err)
	}
	if !st.AutoApprove || !s.autoApprovable(c) || s.carriesPreference(ctx, m.id, c) {
		return false, nil
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	a := newAction(c)
	slog.Info("assistant approval", "member", m.id, "method", c.Method, "action", a.ID, "auto", true)
	a.Outcome, a.Approval, a.DecidedAt = protocol.AssistantActionAutoApproved, "auto", a.CreatedAt
	if err = s.noteAction(ctx, conv, m, a, c.Method+" passed without a card: auto-approval is on."); err != nil {
		return false, fmt.Errorf("record the approval: %w", err)
	}
	m.actions.hold(conv, a, c.Params, c.Shown, nil, entry)
	return true, nil
}

// approveByGrant passes c, which the member's grant covers as d says,
// noted in conv; the call's audit entry names the grant version.
func (s *Service) approveByGrant(ctx, conv context.Context, m *member, c protocol.AssistantConfirmation, turn grant.Origin, d grant.Decision, entry string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	a := newAction(c)
	slog.Info("assistant approval", "member", m.id, "method", c.Method, "action", a.ID, "grant", d.GrantID, "version", d.GrantVersion)
	a.Outcome, a.Approval, a.DecidedAt = protocol.AssistantActionAutoApproved, "grant", a.CreatedAt
	if err := s.noteAction(ctx, conv, m, a, fmt.Sprintf("%s passed without a card: your grant covers %s.", c.Method, d.Capability)); err != nil {
		return false, fmt.Errorf("record the approval: %w", err)
	}
	m.actions.hold(conv, a, c.Params, c.Shown, &grant.Passed{Origin: turn.Name, NeedKey: d.NeedKey, GrantID: d.GrantID, GrantVersion: d.GrantVersion, Judged: d.Judged}, entry)
	return true, nil
}

func (s *Service) Settings(ctx context.Context, id domain.MemberID) (protocol.AssistantSettings, error) {
	st, err := s.cfg.Store.AssistantSettings(ctx, id)
	if err != nil {
		return protocol.AssistantSettings{}, fmt.Errorf("assistant: %w", err)
	}
	return s.withTemporary(ctx, id, settingsOf(st))
}

// setSettings applies p and notes a change of auto-approval in the member's
// transcript, under m.settings so it orders with the calls autoApprove
// passes. Cards already open stay open. Turning auto-approval on ends the
// suggestion; turning it off after it was on stops the suggestion for good,
// since the member has tried it.
func (s *Service) setSettings(ctx context.Context, id domain.MemberID, p protocol.AssistantSettingsParams) (protocol.AssistantSettings, error) {
	if p.Model != nil {
		if err := s.checkModel(ctx, id, p.ModelAgent, *p.Model); err != nil {
			return protocol.AssistantSettings{}, err
		}
	}
	m := s.member(id)
	defer m.notify()
	m.settings.Lock()
	defer m.settings.Unlock()
	st, err := s.cfg.Store.AssistantSettings(ctx, id)
	if err != nil {
		return protocol.AssistantSettings{}, fmt.Errorf("assistant: %w", err)
	}
	was := st.AutoApprove
	st.ApprovalChosen = st.ApprovalChosen || p.AutoApprove != nil || p.Suggestion != ""
	switch p.Suggestion {
	case protocol.AssistantSuggestionLater:
		st.Approvals = 0
		st.Snoozes++
		switch st.Snoozes {
		case 1:
			st.SnoozedUntil = time.Now().Add(firstSnooze).UTC()
		case 2:
			st.SnoozedUntil = time.Now().Add(secondSnooze).UTC()
		default:
			st.NoSuggest = true
		}
	case protocol.AssistantSuggestionNever:
		st.Approvals = 0
		st.NoSuggest = true
	}
	if p.PreferencesEnabled != nil {
		st.PreferencesEnabled = *p.PreferencesEnabled
	}
	if p.Model != nil {
		st.Model, st.ModelAgent = *p.Model, p.ModelAgent
		if st.Model == "" {
			st.ModelAgent = ""
		}
	}
	if p.UseAssistant != nil {
		st.Off = !*p.UseAssistant
	}
	if err = s.setTemporary(ctx, id, p.Temporary); err != nil {
		return protocol.AssistantSettings{}, err
	}
	if p.AutoApprove != nil {
		st.AutoApprove = *p.AutoApprove
		if st.AutoApprove {
			st.Approvals = 0
		} else if was {
			st.NoSuggest = true
		}
	}
	if err = s.cfg.Store.PutAssistantSettings(ctx, id, st); err != nil {
		return protocol.AssistantSettings{}, fmt.Errorf("assistant: %w", err)
	}
	if was == st.AutoApprove {
		return s.withTemporary(ctx, id, settingsOf(st))
	}
	slog.Info("assistant auto-approval changed", "member", id, "auto", st.AutoApprove)
	severity, title, body := "info", "Auto-approval turned off", "Launching, messaging and stopping sessions and saving the environment wait for your approval again."
	if st.AutoApprove {
		severity, title, body = "warning", "Auto-approval turned on", "The assistant launches, messages and stops your sessions and saves the environment without asking. Messaging or stopping another member's session still asks."
	}
	if err = s.note(ctx, m, acphost.Notice{Severity: severity, Title: title, Description: body}); err != nil && !errors.Is(err, ErrRemoving) {
		return protocol.AssistantSettings{}, fmt.Errorf("assistant: %s, but noting it in the transcript failed: %w", strings.ToLower(title), err)
	}
	return s.withTemporary(ctx, id, settingsOf(st))
}

func newAction(c protocol.AssistantConfirmation) protocol.AssistantAction {
	a := protocol.AssistantAction{ID: rand.Text(), Method: c.Method, Summary: c.Summary, OtherOwner: c.OtherOwner, CreatedAt: c.CreatedAt.UTC(), Daily: c.Daily}
	// The socket validated the params, and every action method names its
	// target with these fields; env.save has none, and watch.create nests
	// its target.
	_ = json.Unmarshal(c.Params, &a.Target)
	if c.Method == protocol.MethodWatchCreate {
		var p struct {
			Target *protocol.WatchTarget `json:"target"`
		}
		_ = json.Unmarshal(c.Params, &p)
		a.Target.Watch = p.Target
	}
	var keyed struct {
		IdempotencyKey string `json:"idempotency_key"`
	}
	_ = json.Unmarshal(c.Params, &keyed)
	a.IdempotencyKey = keyed.IdempotencyKey
	return a
}

// noteAction records a in the conversation conv as a notice that clients
// without action records still show. A record of the call's approval also
// needs ctx, the call's, live; an outcome is recorded whatever ctx.
func (s *Service) noteAction(ctx, conv context.Context, m *member, a protocol.AssistantAction, body string) error {
	return s.noteIn(ctx, conv, m, actionNotice(a, body))
}

func actionNotice(a protocol.AssistantAction, body string) acphost.Notice {
	severity, verb := "info", map[string]string{
		protocol.AssistantActionApproved: "Approved", protocol.AssistantActionAutoApproved: "Auto-approved",
		protocol.AssistantActionDeclined: "Declined", protocol.AssistantActionExpired: "Expired",
		protocol.AssistantActionWithdrawn: "Withdrawn", protocol.AssistantActionFailed: "Failed",
		protocol.AssistantActionSucceeded: "Done",
	}[a.Outcome]
	switch a.Outcome {
	case protocol.AssistantActionFailed:
		severity = "error"
	case protocol.AssistantActionExpired:
		severity = "warning"
	}
	if a.RuleID != "" {
		verb += " by rule " + a.RuleID
	}
	return acphost.Notice{Severity: severity, Title: verb + ": " + a.Summary, Description: body, Action: &a}
}

var errConversationEnded = errors.New("a reset discarded the conversation")

func (m *member) conversation() context.Context {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.conv
}

// noteIn is note confined to the conversation conv: once a reset discarded
// conv it writes nothing and returns errConversationEnded. The live session
// is read with conv under m.mu, since reset stops it before discarding conv,
// and conv is checked again under m.op, which reset holds.
func (s *Service) noteIn(ctx, conv context.Context, m *member, n acphost.Notice) error {
	m.mu.Lock()
	current, live := m.conv == conv, m.liveLocked()
	m.mu.Unlock()
	if !current {
		return errConversationEnded
	}
	if live != nil {
		if err := live.acp.Record(n); !errors.Is(err, acphost.ErrClosed) {
			return err
		}
	}
	m.op.Lock()
	defer m.op.Unlock()
	if conv.Err() != nil {
		return errConversationEnded
	}
	return s.recordLocked(ctx, m, n)
}

// noteOutcome records a in conv, unless a reset discarded it, then the
// outcome of a card's call on the card, whether or not the first worked.
func (s *Service) noteOutcome(conv context.Context, m *member, a protocol.AssistantAction, body string) error {
	err := s.noteAction(conv, conv, m, a, body)
	if errors.Is(err, errConversationEnded) {
		err = nil
	}
	return errors.Join(err, s.finishCard(m, a))
}

type heldAction struct {
	conv   context.Context
	action protocol.AssistantAction
	shown  time.Time
	pass   *grant.Passed
	// entry is the queued turn that was running when the call passed.
	entry string
}

// heldActions are the actions whose call was allowed and has not run yet,
// with the conversation that allowed them, by method and exact params: the
// tool socket makes the call with the params it asked to confirm.
type heldActions struct {
	mu   sync.Mutex
	held map[string][]heldAction
}

func (h *heldActions) hold(conv context.Context, a protocol.AssistantAction, params json.RawMessage, shown time.Time, pass *grant.Passed, entry string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held == nil {
		h.held = make(map[string][]heldAction)
	}
	key := a.Method + "\x00" + string(params)
	h.held[key] = append(h.held[key], heldAction{conv, a, shown, pass, entry})
}

// take returns the oldest action held for the call, dropping those of a
// discarded conversation: a reset ended their turn.
func (h *heldActions) take(method string, params json.RawMessage) (heldAction, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := method + "\x00" + string(params)
	queue := slices.DeleteFunc(h.held[key], func(a heldAction) bool { return a.conv.Err() != nil })
	if len(queue) == 0 {
		delete(h.held, key)
		return heldAction{}, false
	}
	if h.held[key] = queue[1:]; len(queue) == 1 {
		delete(h.held, key)
	}
	return queue[0], true
}

// actionCaller is the tool socket's caller: it records the outcome of each
// action call, after the approval approver recorded for it, or as the only
// record of a reversible call.
type actionCaller struct {
	tools.Caller
	s *Service
	m *member
}

func (c actionCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	held, ok := c.m.actions.take(method, params)
	v := grant.Voucher{Card: held.action.ConfirmationID}
	if _, running := c.m.turn(); running != "" && (!ok || held.entry == running) {
		v.Turn = running
	}
	ctx = grant.WithVoucher(ctx, v)
	if !ok && !tools.Reversible(method) {
		return c.Caller.Call(ctx, method, params)
	}
	conv, a := held.conv, held.action
	if !ok {
		conv = c.m.conversation()
		a = newAction(protocol.AssistantConfirmation{Method: method, Params: params, CreatedAt: time.Now()})
		var owner string
		var rpcErr *protocol.Error
		if a.Target.RunID != "" {
			owner, rpcErr = tools.OwnerName(ctx, c.Caller, string(c.m.id), a.Target.RunID)
		}
		a.OtherOwner = owner
		a.Summary = tools.ReversibleSummary(method, params, a.Target.RunID, owner)
		if rpcErr != nil {
			rpcErr = &protocol.Error{Code: rpcErr.Code, Message: "look up the owner of session " + a.Target.RunID + ": " + rpcErr.Message}
			c.record(conv, method, a, params, nil, rpcErr)
			return nil, rpcErr
		}
	}
	if held.pass != nil {
		ctx = grant.WithPass(ctx, *held.pass)
	}
	result, rpcErr := c.Caller.Call(ctx, method, params)
	if replaced := tools.ReplacedOnRun(method, rpcErr); replaced != nil && c.s.cfg.Actions {
		rpcErr, a.Again = replaced, true
	}
	c.record(conv, method, a, params, result, rpcErr)
	return result, rpcErr
}

// record notes the outcome of a's call in conv, from what the screen passes
// of it alone. A failure whose card says more is noted in the card's words.
func (c actionCaller) record(conv context.Context, method string, a protocol.AssistantAction, params, result json.RawMessage, rpcErr *protocol.Error) {
	if rpcErr != nil {
		rpcErr = &protocol.Error{Code: rpcErr.Code, Message: protocol.DailyCardMessage(rpcErr), Data: rpcErr.Data}
	}
	result, rpcErr = tools.ScreenedReply(method, params, result, rpcErr)
	a.FinishedAt = time.Now().UTC()
	body := ""
	if rpcErr != nil {
		a.Outcome, a.Error, body = protocol.AssistantActionFailed, rpcErr.Message, rpcErr.Message
	} else if refused := failureIn(method, result); refused != "" {
		a.Outcome, a.Error, body = protocol.AssistantActionFailed, refused, refused
	} else {
		a.Outcome, a.Result = protocol.AssistantActionSucceeded, created(result, a.Target)
		if a.Result != nil {
			body = "Session " + a.Result.RunID
		}
	}
	// A record that cannot be written must not change the call's result.
	if err := c.s.noteOutcome(conv, c.m, a, body); err != nil {
		slog.Warn("assistant: record the action's outcome", "member", c.m.id, "method", method, "action", a.ID, "error", err)
	}
}

// failureIn is the failure a successful call of method reports in its
// result. A daily write that made something and then failed, as an import
// whose mirror could not fetch or a commit or push it made, failed.
func failureIn(method string, result json.RawMessage) string {
	if tools.IsDaily(method) {
		if failed := protocol.DailyFailure(result); failed != "" {
			return failed
		}
	}
	return refusedIn(result)
}

// refusedIn is the failure a successful call reports in its result, as
// run.pr.create and run.pr.merge do for GitHub's refusal, or for a pull
// request whose creation is uncertain. A merge that landed or a pull
// request created or found after reconciling succeeded, whatever error an
// earlier attempt left in the result.
func refusedIn(result json.RawMessage) string {
	var r struct {
		Error             string `json:"error"`
		CreationUncertain bool   `json:"creation_uncertain"`
		Merged            bool   `json:"merged"`
		Created           bool   `json:"created"`
		Reconciled        bool   `json:"reconciled"`
	}
	if json.Unmarshal(result, &r) != nil || r.Merged || r.Created || r.Reconciled {
		return ""
	}
	if r.Error == "" && r.CreationUncertain {
		return "GitHub may have created the pull request; check before retrying"
	}
	return r.Error
}

// created names the run a call's result holds that its target does not:
// the run it launched.
func created(result json.RawMessage, target protocol.AssistantActionTarget) *protocol.AssistantActionTarget {
	var ids struct {
		Run *protocol.Run `json:"run"`
	}
	if json.Unmarshal(result, &ids) != nil || ids.Run == nil || ids.Run.ID == target.RunID {
		return nil
	}
	return &protocol.AssistantActionTarget{RunID: ids.Run.ID, WorkspaceID: ids.Run.WorkspaceID}
}
