package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/preference"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// PendingCards is the member's cards that wait for a decision and have not
// expired, oldest first, as a push may show them: a card that saves or forgets a
// preference, or sends a saved preference's text, reads only what it does,
// since the push leaves the server and shows on a locked screen.
func (s *Service) PendingCards(ctx context.Context, member domain.MemberID) ([]push.Card, error) {
	rows, err := s.cfg.Store.AssistantCards(ctx, member, protocol.AssistantCardPending)
	if err != nil {
		return nil, fmt.Errorf("assistant: list the pending cards: %w", err)
	}
	out := make([]push.Card, 0, len(rows))
	for _, row := range rows {
		if expired(row) {
			continue
		}
		c, err := cardOf(row)
		if err != nil {
			return nil, err
		}
		card := push.Card{ID: c.ID, Summary: c.Summary, CreatedAt: c.CreatedAt}
		switch {
		case c.PrivateRead != "":
			card.Summary, card.Private, card.SaysWhy = privateReadSummary(c.Method), true, true
		case c.AskedBy != nil:
			card.Summary, card.Private, card.SaysWhy = ruleSummary(c.Method), true, true
		case c.Daily != nil:
			card.Summary, card.Private = dailySummary(c.Daily), true
		case s.privateCard(ctx, member, c.AssistantConfirmation):
			card.Summary, card.Private = privateSummary(c.Method), true
		case c.NotAlone != "" && c.LevelNote == "":
			card.Summary += ". " + c.NotAlone
		}
		out = append(out, card)
	}
	return out, nil
}

// CardMembers lists the members with a card that waits for a decision and
// has not expired.
func (s *Service) CardMembers(ctx context.Context) ([]domain.MemberID, error) {
	rows, err := s.cfg.Store.AssistantCards(ctx, "", protocol.AssistantCardPending)
	if err != nil {
		return nil, fmt.Errorf("assistant: list the pending cards: %w", err)
	}
	var members []domain.MemberID
	for _, row := range rows {
		if !expired(row) && !slices.Contains(members, row.MemberID) {
			members = append(members, row.MemberID)
		}
	}
	return members, nil
}

// expired reports whether waiting card row is past its expiry, which a
// server down at that moment has not recorded yet.
func expired(row store.AssistantCard) bool { return !row.ExpiresAt.After(time.Now()) }

// privateSummaries is what a notification shows for a card that saves or
// forgets a preference; the desktop app keeps the same words.
var privateSummaries = map[string]string{
	protocol.MethodAssistantRemember: "Save a preference",
	protocol.MethodAssistantForget:   "Forget a saved preference",
}

// privateReadSummary is what a notification and the Needs you item show
// for a card a private read raised: the kind of action and why it waits.
func privateReadSummary(method string) string {
	return method + " waits for you: this conversation read a private note"
}

// ruleSummary is what a notification and the Needs you item show for a
// card one of the member's rules raised.
func ruleSummary(method string) string {
	return method + " waits for you because of one of your rules"
}

func privateSummary(method string) string {
	if summary, ok := privateSummaries[method]; ok {
		return summary
	}
	return "An action that uses a saved preference"
}

// dailyKinds name what a daily card's target is, as its notification says.
var dailyKinds = map[string]string{
	protocol.DailyTargetRun: "a session", protocol.DailyTargetWorkspace: "a workspace", protocol.DailyTargetQuestion: "a question",
	protocol.DailyTargetEnvironment: "an environment", protocol.DailyTargetTerminal: "a terminal", protocol.DailyTargetMemory: "a saved memory", protocol.DailyTargetServer: "the server", protocol.DailyTargetMember: "a member",
}

// dailySummary is what a notification shows for daily card d: fixed words
// and the kind of its target, none of the card's own text.
func dailySummary(d *protocol.DailyCard) string {
	if kind, ok := dailyKinds[d.Target.Kind]; ok {
		return "An action on " + kind
	}
	return "An action"
}

// CardState is the state of the member's card id and its summary as a
// push may show it. A waiting card past its expiry is expired, whether or
// not the server recorded that yet.
func (s *Service) CardState(ctx context.Context, member domain.MemberID, id string) (string, string, error) {
	c, err := s.Card(ctx, member, id)
	if err != nil {
		return "", "", err
	}
	if c.State == protocol.AssistantCardPending && !c.ExpiresAt.After(time.Now()) {
		c.State = protocol.AssistantCardExpired
	}
	switch {
	case c.PrivateRead != "":
		return c.State, privateReadSummary(c.Method), nil
	case c.AskedBy != nil:
		return c.State, ruleSummary(c.Method), nil
	case c.Daily != nil:
		return c.State, dailySummary(c.Daily), nil
	case s.privateCard(ctx, member, c.AssistantConfirmation):
		return c.State, privateSummary(c.Method), nil
	}
	return c.State, c.Summary, nil
}

// privateCard reports whether c saves, forgets or sends a saved preference,
// or shows a saved rule's words, in its parameters or in the text the card
// shows, which a template
// launch renders from parameters nested in its own. Disabled preferences
// count, and a card found private stays so: disabling a preference while
// its card waits must not let the card's text reach a locked screen.
func (s *Service) privateCard(ctx context.Context, member domain.MemberID, c protocol.AssistantConfirmation) bool {
	if c.PrivateRead != "" {
		return true
	}
	if _, ok := privateSummaries[c.Method]; ok {
		return true
	}
	if _, ok := s.privateCards.Load(c.ID); ok {
		return true
	}
	if !s.sendsPreference(ctx, member, c) && !s.showsRuleWords(ctx, member, c) {
		return false
	}
	s.privateCards.Store(c.ID, true)
	return true
}

// showsRuleWords reports whether the text c shows holds the words of one of
// the member's rules or a title the index lists, as a connector compares
// them. A failed read counts as holding them.
func (s *Service) showsRuleWords(ctx context.Context, member domain.MemberID, c protocol.AssistantConfirmation) bool {
	if s.cfg.MemoryNeverOn {
		return false
	}
	words, err := s.memoryWords(ctx, member)
	return err != nil || showsAny(words, Card{AssistantConfirmation: c}.shownValues())
}

// sendsPreference reports whether c's parameters or shown text hold the
// text of any of the member's preferences, enabled or not. A failed read
// counts as holding one.
func (s *Service) sendsPreference(ctx context.Context, member domain.MemberID, c protocol.AssistantConfirmation) bool {
	if s.cfg.Preferences == nil {
		return false
	}
	var sent struct {
		Task    string `json:"task"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(c.Params, &sent)
	words := preference.Words(preference.Normalize(strings.Join([]string{sent.Task, sent.Message, c.Summary, c.Task, c.Reason}, "\n")))
	listed, err := s.cfg.Preferences.List(ctx, member, protocol.PreferenceListParams{IncludeDisabled: true})
	if err != nil {
		return true
	}
	for _, p := range listed.Preferences {
		if preference.Index(words, preference.Words(p.Text)) >= 0 {
			return true
		}
	}
	return false
}

// cardsChanged tells the bus member's cards changed, for their devices'
// notifications. It runs under the card's locks, so it publishes apart.
func (s *Service) cardsChanged(member domain.MemberID) {
	if s.cfg.Bus == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := s.cfg.Bus.Publish(ctx, events.Event{
			WorkspaceID: events.ServerScope, ActorID: member, Payload: events.AssistantCardsPayload{MemberID: member},
		}); err != nil {
			slog.Warn("assistant: announce a card change", "member", member, "error", err)
		}
	}()
}
