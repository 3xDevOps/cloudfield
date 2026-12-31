package assistant

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/memberevent"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	// confirmTTL is how long a card raised in a turn from a Cloudfield door
	// stays open; its call waits for it that long.
	confirmTTL = 10 * time.Minute
	// parkTTL is how long a card raised in a connector turn stays open; its
	// call does not wait.
	parkTTL = 24 * time.Hour

	restartedWhileRunning = "the server restarted while it ran; check before retrying"
)

var (
	// ErrNoConfirmation means no pending confirmation has the id: it was
	// answered, expired or withdrawn by a reset.
	ErrNoConfirmation = errors.New("assistant: no such pending confirmation")

	errDeclined     = errors.New("the member declined this action")
	errSuperseded   = errors.New("the same call was asked again; its card answers the newer call")
	errTurnEnded    = errors.New("the turn ended before the member answered; the card stays open, and approving it runs the call on the server")
	errExpired      = errors.New("the member did not answer before the card expired")
	errSessionEnded = errors.New("a reset discarded the conversation before the member answered")
)

// parkedText is what a parked call returns to the model, with the card's id.
const parkedText = "Waiting for approval as card %s; the server runs it when the member approves and writes the outcome into this conversation. Do not call it again."

// Origin is where a turn's prompt came from, stamped by the server from the
// transport that carried it. Door makes a Cloudfield client's origin and
// ConnectorOrigin a connector's; no RPC param reaches ConnectorOrigin.
type Origin struct {
	protocol.AssistantOrigin
	// Grant is the connector grant whose connector started the turn, and
	// Scopes the scopes it holds.
	Grant  string   `json:"grant,omitempty"`
	Scopes []string `json:"scopes,omitempty"`
	// Batch is the wake batch of a turn the Assistant started on its own,
	// set only by the server that started it.
	Batch string `json:"batch,omitempty"`
}

// WakeOrigin is the origin of the turn the Assistant started on its own
// for wake batch batch.
func WakeOrigin(batch string) Origin {
	return Origin{AssistantOrigin: protocol.AssistantOrigin{Door: protocol.AssistantDoorWake}, Batch: batch}
}

// Door is the origin of a prompt from a Cloudfield client that names itself
// door, for display; an unknown name is the dashboard.
func Door(door string) Origin {
	if !slices.Contains([]string{protocol.AssistantDoorPhone, protocol.AssistantDoorDesktop}, door) {
		door = protocol.AssistantDoorDashboard
	}
	return Origin{AssistantOrigin: protocol.AssistantOrigin{Door: door}}
}

// ConnectorOrigin is the origin of a prompt that connector connectorID of
// client sent under grant, which holds scopes.
func ConnectorOrigin(client, connectorID, grant string, scopes []string) Origin {
	return Origin{AssistantOrigin: protocol.AssistantOrigin{Door: protocol.AssistantDoorConnector, Client: client, ConnectorID: connectorID},
		Grant: grant, Scopes: slices.Clone(scopes)}
}

func (o Origin) String() string {
	if o.Door == protocol.AssistantDoorConnector {
		return "connector:" + o.Client + " " + o.ConnectorID
	}
	return o.Door
}

// parks reports whether a card raised in a turn from o returns at once:
// nobody watches a connector turn or one the Assistant started on its own
// in the panel.
func (o Origin) parks() bool {
	return o.Door == protocol.AssistantDoorConnector || o.Door == protocol.AssistantDoorWake
}

// ForGrant is o as grant.Decide reads it; running is whether a queued turn
// runs. Its name is what the server knows: person for a member's own turn,
// whatever door the client named, connector:<id>, or wake:<batch>.
func (o Origin) ForGrant(running bool) grant.Origin {
	if o.Door == protocol.AssistantDoorWake {
		return grant.Origin{Name: "wake:" + o.Batch, Running: true}
	}
	if o.Door == protocol.AssistantDoorConnector {
		return grant.Origin{Name: "connector:" + o.ConnectorID, Connector: true, Scopes: o.Scopes, Running: running}
	}
	return grant.Origin{Name: "person", Running: running}
}

// Card is one of a member's approval cards and the origin of the turn that
// raised it.
type Card struct {
	protocol.AssistantConfirmation
	Origin Origin
	// Generation is the conversation the card belongs to.
	Generation int64
}

// FullText is the card as a connector shows it to be decided by echo: the
// summary, then every field the call sends, whole, one per line in name
// order, and a template launch's task as its params render it.
func (c Card) FullText() string {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(c.Params, &fields)
	var b strings.Builder
	b.WriteString(c.Summary)
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		value := string(fields[name])
		var text string
		if json.Unmarshal(fields[name], &text) == nil {
			value = oneLine(text)
		}
		fmt.Fprintf(&b, "\n%s: %s", name, value)
	}
	if c.Task != "" {
		fmt.Fprintf(&b, "\nrendered task: %s", oneLine(c.Task))
	}
	return b.String()
}

// oneLine is text as one line of a card's full text: quoted, with escapes,
// when it holds a line break or another character that is not printed as
// itself, so a value cannot pose as another field or reorder the line.
func oneLine(text string) string {
	if strings.ContainsFunc(text, func(r rune) bool { return r != ' ' && !unicode.IsPrint(r) }) {
		return strconv.Quote(text)
	}
	return text
}

// confirmations holds the calls waiting for one member's cards. changed
// runs after a card changes and must not block.
type confirmations struct {
	now     func() time.Time
	ttl     time.Duration
	parkTTL time.Duration
	changed func()

	mu      sync.Mutex
	waiting map[string]waiter
}

// waiter is a call waiting for a card, made in the session's turn.
type waiter struct {
	ch   chan error
	turn int64
}

func newConfirmations(changed func()) *confirmations {
	return &confirmations{now: time.Now, ttl: confirmTTL, parkTTL: parkTTL, changed: changed, waiting: make(map[string]waiter)}
}

// wait registers a call made in turn waiting for card id; one already
// waiting for it stops with errSuperseded.
func (r *confirmations) wait(id string, turn int64) chan error {
	ch := make(chan error, 1)
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.waiting[id]; ok {
		old.ch <- errSuperseded
	}
	r.waiting[id] = waiter{ch, turn}
	return ch
}

// answer hands the decision on card id to the call waiting for it, and
// reports whether one was.
func (r *confirmations) answer(id string, err error) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.waiting[id]
	if ok {
		delete(r.waiting, id)
		w.ch <- err
	}
	return ok
}

// release ends with errTurnEnded the waits of calls made in turn upTo or
// before, leaving the cards pending: those turns are over. A later turn's
// waits stay.
func (r *confirmations) release(upTo int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, w := range r.waiting {
		if w.turn <= upTo {
			delete(r.waiting, id)
			w.ch <- errTurnEnded
		}
	}
}

// turnNow is the number of the live session's current turn, 0 with none.
func (m *member) turnNow() int64 {
	if live := m.live(); live != nil {
		return live.acp.Turn()
	}
	return 0
}

// leave stops waiting for card id. answered is set when the decision came
// first, which leave then returns.
func (r *confirmations) leave(id string, ch chan error) (answered bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.waiting[id].ch == ch {
		delete(r.waiting, id)
		return false, nil
	}
	return true, <-ch
}

// raise stores c as a pending card of a turn from origin in the member's
// conversation, filling its id, times and state, and returns that
// conversation's generation. A pending card of the conversation with the
// same call is c's card instead, so approving the call runs it once. Unless
// the card parks, the returned channel receives the member's decision.
func (s *Service) raise(ctx context.Context, m *member, c *protocol.AssistantConfirmation, origin Origin, park bool) (chan error, int64, error) {
	r := m.confirms
	// Two equal calls at once must not both find no card and make two.
	m.raising.Lock()
	defer m.raising.Unlock()
	// A call of a turn that turning the assistant off ended raises no card,
	// while it is off or once it is on again.
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if err := s.refuseOff(ctx, m.id); err != nil {
		return nil, 0, err
	}
	conv, err := s.stored(ctx, m.id)
	if err != nil {
		return nil, 0, err
	}
	open, err := s.cfg.Store.AssistantCards(ctx, m.id, protocol.AssistantCardPending)
	if err != nil {
		return nil, 0, fmt.Errorf("list the open cards: %w", err)
	}
	for _, row := range open {
		held, decodeErr := cardOf(row)
		// A card that would read differently now, in its summary, why the
		// conversation's level asks, why the Assistant did not answer alone
		// or its whole daily card, acts on a newer version of its row, or
		// another connector's turn raised, is not this call's.
		if decodeErr != nil || row.Generation != conv.Generation || row.Method != c.Method || row.Params != string(c.Params) ||
			held.Summary != c.Summary || held.LevelNote != c.LevelNote || held.NotAlone != c.NotAlone || !reflect.DeepEqual(held.Daily, c.Daily) ||
			!row.ShownAt.Equal(c.Shown) || held.Origin.Door != origin.Door || held.Origin.Grant != origin.Grant {
			continue
		}
		c.ID, c.CreatedAt, c.ExpiresAt, c.State = row.ID, row.CreatedAt, row.ExpiresAt, row.State
		if park {
			return nil, conv.Generation, nil
		}
		answer := r.wait(c.ID, m.turnNow())
		// A decision made before the wait was registered went elsewhere.
		if now, readErr := s.cfg.Store.AssistantCard(ctx, m.id, c.ID); readErr != nil || now.State != protocol.AssistantCardPending {
			if answered, decision := r.leave(c.ID, answer); answered {
				answer <- decision
				return answer, conv.Generation, nil
			}
			if readErr != nil {
				return nil, 0, fmt.Errorf("read card %s: %w", c.ID, readErr)
			}
			return nil, 0, fmt.Errorf("card %s was decided while this call asked again: it is %s; the server records the outcome in the conversation", c.ID, now.State)
		}
		return answer, conv.Generation, nil
	}
	c.ID, c.CreatedAt = rand.Text(), r.now().UTC()
	c.ExpiresAt = c.CreatedAt.Add(r.ttl)
	if park {
		c.ExpiresAt = c.CreatedAt.Add(r.parkTTL)
	}
	c.State, c.Origin = protocol.AssistantCardPending, origin.AssistantOrigin
	row, err := cardRow(m.id, *c, origin)
	if err != nil {
		return nil, 0, err
	}
	row.Generation = conv.Generation
	var answer chan error
	if !park {
		answer = r.wait(c.ID, m.turnNow())
	}
	if err = s.cfg.Store.AddAssistantCard(context.WithoutCancel(ctx), row); err != nil {
		if answer != nil {
			_, _ = r.leave(c.ID, answer)
		}
		return nil, 0, fmt.Errorf("store the card: %w", err)
	}
	s.expireAt(m, c.ID, c.ExpiresAt)
	r.changed()
	s.cardsChanged(m.id)
	return answer, conv.Generation, nil
}

func cardRow(member domain.MemberID, c protocol.AssistantConfirmation, origin Origin) (*store.AssistantCard, error) {
	card, err := json.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("encode the card: %w", err)
	}
	o, err := json.Marshal(origin)
	if err != nil {
		return nil, fmt.Errorf("encode the card's origin: %w", err)
	}
	return &store.AssistantCard{ID: c.ID, MemberID: member, Method: c.Method, Params: string(c.Params), Card: string(card), Origin: string(o),
		State: c.State, ShownAt: c.Shown, CreatedAt: c.CreatedAt, ExpiresAt: c.ExpiresAt}, nil
}

func cardOf(row store.AssistantCard) (Card, error) {
	var out Card
	if err := json.Unmarshal([]byte(row.Card), &out.AssistantConfirmation); err != nil {
		return Card{}, fmt.Errorf("assistant: decode card %s: %w", row.ID, err)
	}
	if err := json.Unmarshal([]byte(row.Origin), &out.Origin); err != nil {
		return Card{}, fmt.Errorf("assistant: decode the origin of card %s: %w", row.ID, err)
	}
	out.Params, out.State, out.Shown, out.Generation = json.RawMessage(row.Params), row.State, row.ShownAt, row.Generation
	out.DecidedAt = row.DecidedAt
	out.Origin.Door = cmp.Or(out.Origin.Door, protocol.AssistantDoorDashboard)
	out.AssistantConfirmation.Origin = out.Origin.AssistantOrigin
	if out.Daily != nil {
		out.DailyDigest = protocol.DailyDigest(out.Daily)
	}
	return out, nil
}

// openCards are the cards of the member's conversation still listed:
// pending, approved or running, plus the newest completed install.
func (s *Service) openCards(ctx context.Context, id domain.MemberID) ([]protocol.AssistantConfirmation, error) {
	conv, err := s.stored(ctx, id)
	if err != nil {
		return nil, err
	}
	rows, err := s.cfg.Store.AssistantCards(ctx, id, protocol.AssistantCardPending, protocol.AssistantCardApproved, protocol.AssistantCardRunning)
	if err != nil {
		return nil, fmt.Errorf("assistant: list the cards: %w", err)
	}
	out := make([]protocol.AssistantConfirmation, 0, len(rows))
	for _, row := range rows {
		if row.Generation != conv.Generation {
			continue
		}
		c, err := cardOf(row)
		if err != nil {
			return nil, err
		}
		c.Private = s.privateCard(ctx, id, c.AssistantConfirmation)
		s.fillAskedBy(ctx, id, &c.AssistantConfirmation)
		out = append(out, c.AssistantConfirmation)
	}
	if s.cfg.Sandbox && s.cfg.Installs != nil {
		cards, err := s.cfg.Installs.Cards(ctx, id)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			slog.Warn("assistant: environment install cards unavailable", "member", id)
			return out, nil
		}
		out = append(out, cards...)
	}
	return out, nil
}

// Card returns one of the member's cards, in any state.
func (s *Service) Card(ctx context.Context, member domain.MemberID, id string) (Card, error) {
	row, err := s.cfg.Store.AssistantCard(ctx, member, id)
	if errors.Is(err, store.ErrNotFound) {
		return Card{}, fmt.Errorf("%w: %s", ErrNoConfirmation, id)
	}
	if err != nil {
		return Card{}, fmt.Errorf("assistant: read card %s: %w", id, err)
	}
	return cardOf(*row)
}

// Confirm decides the member's pending card id. The first decision wins; a
// later one, or one on a card past its expiry or of an earlier
// conversation, gets ErrNoConfirmation.
func (s *Service) Confirm(ctx context.Context, member domain.MemberID, id string, approve bool) error {
	m := s.member(member)
	if s.cfg.Sandbox && s.cfg.Installs != nil && strings.HasPrefix(id, InstallCardPrefix) {
		return s.confirmInstall(ctx, m, id, approve)
	}
	row, err := s.cfg.Store.AssistantCard(ctx, member, id)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%w: %s", ErrNoConfirmation, id)
	}
	if err != nil {
		return fmt.Errorf("assistant: read card %s: %w", id, err)
	}
	current, err := s.current(ctx, m, row.Generation)
	switch {
	case err != nil:
		return err
	case !current:
		if err = s.withdraw(ctx, m, id, errSessionEnded); err != nil {
			return err
		}
		return fmt.Errorf("%w: %s", ErrNoConfirmation, id)
	case row.State == protocol.AssistantCardPending && !m.confirms.now().Before(row.ExpiresAt):
		if err = s.decide(ctx, m, id, protocol.AssistantCardExpired); err != nil && !errors.Is(err, ErrNoConfirmation) {
			return err
		}
		return fmt.Errorf("%w: %s", ErrNoConfirmation, id)
	}
	state := protocol.AssistantCardDeclined
	if approve {
		state = protocol.AssistantCardApproved
	}
	return s.decide(ctx, m, id, state)
}

// decide moves card id from pending to state, then hands an approval to
// the call waiting for the card, or else runs the call itself, and records
// any other decision in the conversation.
func (s *Service) decide(ctx context.Context, m *member, id, state string) error {
	// raise registers a call's wait, then reads the card again; a decision
	// between the two would reach neither the wait nor the call.
	m.raising.Lock()
	defer m.raising.Unlock()
	moved, err := s.cfg.Store.MoveAssistantCard(ctx, m.id, id, []string{protocol.AssistantCardPending}, store.AssistantCardMove{State: state, Decided: true})
	if err != nil {
		return fmt.Errorf("assistant: decide card %s: %w", id, err)
	}
	if !moved {
		return fmt.Errorf("%w: %s", ErrNoConfirmation, id)
	}
	m.notify()
	s.cardsChanged(m.id)
	card, err := s.Card(context.WithoutCancel(ctx), m.id, id)
	if err != nil {
		// A card that cannot be read cannot run or be recorded.
		if state == protocol.AssistantCardApproved {
			err = errors.Join(err, s.fail(m, id, protocol.AssistantCardApproved, err.Error()))
		}
		m.confirms.answer(id, err)
		return err
	}
	c := card.AssistantConfirmation
	approved := state == protocol.AssistantCardApproved
	cause := map[string]error{protocol.AssistantCardDeclined: errDeclined, protocol.AssistantCardExpired: errExpired,
		protocol.AssistantCardWithdrawn: errSessionEnded}[state]
	countErr := s.countApproval(context.WithoutCancel(ctx), m, c, approved)
	if countErr != nil {
		countErr = fmt.Errorf("count the approval: %w", countErr)
		cause = errors.Join(cause, countErr)
		if approved {
			cause = errors.Join(cause, s.fail(m, id, protocol.AssistantCardApproved, cause.Error()))
		}
	}
	if approved && countErr == nil {
		if !m.confirms.answer(id, nil) {
			s.spawn(func() { s.runParked(m, id, nil) })
		}
		return nil
	}
	var nerr error
	if current, cerr := s.current(context.WithoutCancel(ctx), m, card.Generation); cerr != nil {
		nerr = cerr
	} else if state != protocol.AssistantCardWithdrawn && current {
		a := newAction(c)
		a.ConfirmationID, a.DecidedAt = c.ID, time.Now().UTC()
		a.Outcome, a.FinishedAt = refusal(cause), a.DecidedAt
		if a.Outcome == protocol.AssistantActionFailed {
			a.Error = cause.Error()
		}
		nerr = s.noteOutcome(m.conversation(), m, a, cause.Error())
	}
	m.confirms.answer(id, cause)
	if nerr != nil {
		nerr = fmt.Errorf("recording it failed: %w", nerr)
	}
	if err = errors.Join(countErr, nerr); err != nil {
		return fmt.Errorf("assistant: card %s: %w", id, err)
	}
	return nil
}

// expireAt expires card id at its expiry, if it is still pending then, and
// tries again a minute later when the store refuses.
func (s *Service) expireAt(m *member, id string, at time.Time) {
	time.AfterFunc(time.Until(at), func() {
		s.spawn(func() {
			err := s.decide(s.ctx, m, id, protocol.AssistantCardExpired)
			if err == nil || errors.Is(err, ErrNoConfirmation) || s.ctx.Err() != nil {
				return
			}
			slog.Warn("assistant: expire the card; trying again in a minute", "member", m.id, "card", id, "error", err)
			s.expireAt(m, id, time.Now().Add(time.Minute))
		})
	})
}

// current reports whether generation is the member's conversation.
func (s *Service) current(ctx context.Context, m *member, generation int64) (bool, error) {
	conv, err := s.stored(ctx, m.id)
	if err != nil {
		return false, err
	}
	return conv.Generation == generation, nil
}

// withdraw withdraws card id unless something started it, and ends the
// wait of its call with cause.
func (s *Service) withdraw(ctx context.Context, m *member, id string, cause error) error {
	_, err := s.withdrawCard(ctx, m, id, cause)
	return err
}

// withdrawCard is withdraw that reports whether it moved the card.
func (s *Service) withdrawCard(ctx context.Context, m *member, id string, cause error) (bool, error) {
	moved, err := s.cfg.Store.MoveAssistantCard(ctx, m.id, id, []string{protocol.AssistantCardPending, protocol.AssistantCardApproved},
		store.AssistantCardMove{State: protocol.AssistantCardWithdrawn, Error: cause.Error()})
	if err != nil {
		return false, fmt.Errorf("assistant: withdraw card %s: %w", id, err)
	}
	m.confirms.answer(id, cause)
	m.notify()
	s.cardsChanged(m.id)
	return moved, nil
}

// StopApproved ends member's approved card id as failed with why before any
// claim runs it, and reports whether it did; a card no longer approved is
// left as it is.
func (s *Service) StopApproved(ctx context.Context, member domain.MemberID, id, why string) (bool, error) {
	m := s.member(member)
	card, err := s.Card(ctx, member, id)
	if err != nil {
		return false, fmt.Errorf("assistant: stop card %s: %w", id, err)
	}
	m.raising.Lock()
	defer m.raising.Unlock()
	moved, err := s.cfg.Store.MoveAssistantCard(ctx, member, id, []string{protocol.AssistantCardApproved},
		store.AssistantCardMove{State: protocol.AssistantCardFailed, Error: why})
	if err != nil || !moved {
		if err != nil {
			err = fmt.Errorf("assistant: stop card %s: %w", id, err)
		}
		return false, err
	}
	m.notify()
	s.cardsChanged(member)
	if current, cerr := s.current(ctx, m, card.Generation); cerr != nil || !current {
		return true, cerr
	}
	a := newAction(card.AssistantConfirmation)
	a.ConfirmationID, a.DecidedAt = id, time.Now().UTC()
	a.Outcome, a.Error, a.FinishedAt = protocol.AssistantActionFailed, why, a.DecidedAt
	return true, s.noteOutcome(m.conversation(), m, a, why)
}

// endCard withdraws card id, claimed for a call that a reset discarded
// the conversation of before the call ran.
func (s *Service) endCard(m *member, id string) error {
	if id == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := s.cfg.Store.MoveAssistantCard(ctx, m.id, id, []string{protocol.AssistantCardRunning},
		store.AssistantCardMove{State: protocol.AssistantCardWithdrawn, Error: errConversationEnded.Error() + " before its call ran"}); err != nil {
		return fmt.Errorf("assistant: withdraw card %s: %w", id, err)
	}
	m.notify()
	s.cardsChanged(m.id)
	return nil
}

// withdrawAll withdraws the member's cards nothing has started, with cause,
// and returns the lines that end the daily ones among them, for the caller
// to record. A card decided or raised while a reset runs belongs to the old
// generation, which claim and Confirm refuse.
func (s *Service) withdrawAll(ctx context.Context, m *member, cause error) ([]acphost.Notice, error) {
	rows, err := s.cfg.Store.AssistantCards(ctx, m.id, protocol.AssistantCardPending, protocol.AssistantCardApproved)
	if err != nil {
		return nil, fmt.Errorf("assistant: list the cards to withdraw: %w", err)
	}
	var lines []acphost.Notice
	for _, row := range rows {
		moved, err := s.withdrawCard(ctx, m, row.ID, cause)
		if err != nil {
			return lines, err
		}
		if moved {
			lines = append(lines, withdrawnLines(row, cause)...)
		}
	}
	return lines, nil
}

// claim takes the run of approved card c for action a, which records it.
// Only one claim of a card succeeds, whichever path makes it, and none of a
// card of an earlier conversation or of a member who has the assistant off,
// which it withdraws.
func (s *Service) claim(ctx context.Context, m *member, c Card, a protocol.AssistantAction) (bool, error) {
	current, err := s.current(ctx, m, c.Generation)
	if err != nil {
		return false, fmt.Errorf("claim card %s: %w", c.ID, err)
	}
	if !current {
		return false, s.withdraw(ctx, m, c.ID, errSessionEnded)
	}
	// Turning the assistant off withdraws the cards under raising, so a
	// claim is wholly before that or finds the card withdrawn.
	m.raising.Lock()
	defer m.raising.Unlock()
	if err = s.refuseOff(ctx, m.id); errors.Is(err, ErrOff) {
		return false, s.withdraw(ctx, m, c.ID, ErrOff)
	} else if err != nil {
		// Left approved, the card would run at the next server start.
		err = fmt.Errorf("claim card %s: %w", c.ID, err)
		return false, errors.Join(err, s.fail(m, c.ID, protocol.AssistantCardApproved, err.Error()))
	}
	ok, err := s.cfg.Store.MoveAssistantCard(ctx, m.id, c.ID, []string{protocol.AssistantCardApproved},
		store.AssistantCardMove{State: protocol.AssistantCardRunning, ActionID: a.ID})
	if err != nil {
		return false, fmt.Errorf("claim card %s: %w", c.ID, err)
	}
	m.notify()
	return ok, nil
}

// fail records card id, in state from, as failed with why.
func (s *Service) fail(m *member, id, from, why string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	moved, err := s.cfg.Store.MoveAssistantCard(ctx, m.id, id, []string{from},
		store.AssistantCardMove{State: protocol.AssistantCardFailed, Error: why})
	if err != nil {
		return fmt.Errorf("record card %s as failed: %w", id, err)
	}
	m.notify()
	if moved {
		return s.cardFailed(ctx, m.id, id)
	}
	return nil
}

// cardFailed records card id's failure as member's event.
func (s *Service) cardFailed(ctx context.Context, member domain.MemberID, id string) error {
	if s.cfg.Events == nil {
		return nil
	}
	if err := s.cfg.Events.Record(ctx, memberevent.Event{Member: member, NeedKey: domain.CardFailedNeed(id), Kind: memberevent.KindCard}); err != nil {
		return fmt.Errorf("card %s failed: %w", id, err)
	}
	return nil
}

// finishCard records the outcome of the call a card's action a made.
func (s *Service) finishCard(m *member, a protocol.AssistantAction) error {
	state := map[string]string{protocol.AssistantActionSucceeded: protocol.AssistantCardSucceeded, protocol.AssistantActionFailed: protocol.AssistantCardFailed}[a.Outcome]
	if a.ConfirmationID == "" || state == "" {
		return nil
	}
	result, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("encode the outcome of card %s: %w", a.ConfirmationID, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	moved, err := s.cfg.Store.MoveAssistantCard(ctx, m.id, a.ConfirmationID, []string{protocol.AssistantCardRunning},
		store.AssistantCardMove{State: state, Result: string(result), Error: a.Error})
	if err != nil {
		return fmt.Errorf("record the outcome on card %s: %w", a.ConfirmationID, err)
	}
	m.notify()
	if moved && state == protocol.AssistantCardFailed {
		return s.cardFailed(ctx, m.id, a.ConfirmationID)
	}
	return nil
}

// runParked runs approved card id, whose call no longer waits for it,
// through the member's own caller with its stored params. It first builds
// the card again from those params and fails, running nothing, when the
// card would read differently now. ready, when set, is waited for first.
func (s *Service) runParked(m *member, id string, ready <-chan struct{}) {
	if ready != nil {
		select {
		case <-ready:
		case <-s.ctx.Done():
			return
		}
	}
	ctx := s.ctx
	card, err := s.Card(ctx, m.id, id)
	if err != nil && s.ctx.Err() != nil {
		// Closing: the next start runs the approved card.
		return
	}
	if err != nil {
		// An approved card nothing can read would read Approved forever.
		slog.Warn("assistant: run the approved card", "member", m.id, "card", id, "error", errors.Join(err, s.fail(m, id, protocol.AssistantCardApproved, err.Error())))
		return
	}
	c, conv := card.AssistantConfirmation, m.conversation()
	a := newAction(c)
	a.ConfirmationID, a.DecidedAt = c.ID, time.Now().UTC()
	if ok, cerr := s.claim(ctx, m, card, a); cerr != nil || !ok {
		if cerr != nil {
			slog.Warn("assistant: run the approved card", "member", m.id, "card", id, "error", errors.Join(cerr, s.fail(m, id, protocol.AssistantCardApproved, cerr.Error())))
		}
		return
	}
	srv := s.toolServer(m)
	if card.Origin.Door == protocol.AssistantDoorWake {
		// Its card was built with nothing assistant-actions adds.
		srv.Actions = false
	}
	rpcErr := srv.Reachable(c.Method, c.Params)
	if rpcErr == nil {
		rpcErr = unchanged(ctx, srv, c)
	}
	if rpcErr == nil {
		a.Outcome, a.Approval = protocol.AssistantActionApproved, "card"
		if err = s.noteAction(ctx, conv, m, a, c.Method+" runs now: you approved its card after the call that asked stopped waiting."); err != nil {
			rpcErr = &protocol.Error{Code: protocol.CodeInternal, Message: "record the approval: " + err.Error()}
		}
	}
	if rpcErr != nil {
		a.Outcome, a.Approval, a.Error, a.FinishedAt = protocol.AssistantActionFailed, "", protocol.DailyCardMessage(rpcErr), time.Now().UTC()
		a.Again = tools.FactChanged(rpcErr)
		if nerr := s.noteOutcome(conv, m, a, a.Error); nerr != nil {
			slog.Warn("assistant: record the approved card's failure", "member", m.id, "card", id, "error", nerr)
		}
		return
	}
	m.actions.hold(conv, a, c.Params, c.Shown, nil, "")
	_, _ = srv.Call(ctx, c.Method, c.Params)
}

// rereads is whether an approved card of method is built again before
// its call runs, as well as when it was parked.
func rereads(method string) bool {
	return method == protocol.MethodRunPause || method == protocol.MethodRunResume || method == protocol.MethodRunReview
}

// unchanged refuses the call of approved card c when the card would read
// differently now, or when a fact its daily card was made on changed; an
// answer's, while assistant-actions is on, when the session replaced its
// question since. A
// card rereads names, or a daily card, may differ in the session's title
// alone, which its agent rewrites while it works.
func unchanged(ctx context.Context, srv *tools.Server, c protocol.AssistantConfirmation) *protocol.Error {
	if c.Method == protocol.MethodQuestionAnswer && srv.Actions {
		return srv.AnswerReplaced(ctx, c)
	}
	if rpcErr := srv.Recheck(ctx, c); rpcErr != nil {
		return rpcErr
	}
	fresh := protocol.AssistantConfirmation{Method: c.Method, Params: c.Params, Defaults: c.Defaults, Reason: c.Reason}
	if rpcErr := srv.Resummarize(ctx, &fresh); rpcErr != nil {
		return rpcErr
	}
	same := fresh.Summary == c.Summary
	if c.Daily != nil || fresh.Daily != nil {
		same = protocol.SameDailyCard(fresh.Daily, c.Daily)
	}
	if !same && rereads(c.Method) {
		p, _ := protocol.DecodeParams[protocol.RunIDParams](c.Params)
		same = untitled(fresh.Summary, p.RunID) == untitled(c.Summary, p.RunID)
	}
	if same {
		return nil
	}
	if fresh.Summary == c.Summary {
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("The card changed after you approved it, so nothing was run.\n%s changed after the card was made.", dailyChange(c.Daily, fresh.Daily))}
	}
	return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("The card changed after you approved it, so nothing was run.\nYou approved: %s\nIt now reads: %s", c.Summary, fresh.Summary)}
}

// dailyChange names the first part of daily card was that now reads
// otherwise in now.
func dailyChange(before, after *protocol.DailyCard) string {
	if before == nil || after == nil {
		return "What the card shows"
	}
	was, now := protocol.PinnedDailyCard(*before), protocol.PinnedDailyCard(*after)
	for i, line := range was.Lines {
		if i >= len(now.Lines) || now.Lines[i] != line {
			return line.Label
		}
	}
	if len(now.Lines) > len(was.Lines) {
		return now.Lines[len(was.Lines)].Label
	}
	if !reflect.DeepEqual(was.Body, now.Body) {
		if was.Body != nil {
			return cmp.Or(was.Body.Label, "The card's table")
		}
		return cmp.Or(now.Body.Label, "The card's table")
	}
	for i, fact := range was.Facts {
		if i >= len(now.Facts) || now.Facts[i] != fact {
			return fact.Label
		}
	}
	return "What the card shows"
}

// untitled is card summary with the quoted title of session id taken out.
func untitled(summary, id string) string {
	at := "session " + id + " ("
	i := strings.Index(summary, at)
	if i < 0 {
		return summary
	}
	i += len(at)
	title, err := strconv.QuotedPrefix(summary[i:])
	if err != nil {
		return summary
	}
	return summary[:i] + summary[i+len(title):]
}

// Resume picks the members' queues and cards up after a restart: a turn or
// a card's call that was running is marked interrupted or failed, never run
// again; waiting prompts and approved cards nothing started run once runs
// are recovered; a pending card expires on time. The ready containers an
// earlier server process left are removed.
func (s *Service) Resume(ctx context.Context) error {
	if err := s.recoverLogs(ctx); err != nil {
		return err
	}
	// Not fatal: each member's next start removes what is left.
	if err := s.cfg.Host.ReleaseReadyAssistantContainers(ctx); err != nil {
		slog.Warn("assistant: remove the ready containers an earlier server left", "error", err)
	}
	// A server that stopped between storing "off" and its cleanup, or during
	// an install, left the containers; not fatal either, as above.
	off, offErr := s.cfg.Store.AssistantOffMembers(ctx)
	if offErr != nil {
		slog.Warn("assistant: list the members who turned it off", "error", offErr)
	}
	for _, id := range off {
		if offErr = s.turnOff(ctx, id); offErr != nil {
			slog.Warn("assistant: finish turning it off for a member", "member", id, "error", offErr)
		}
	}
	if err := s.PruneOneOffLogs(time.Now()); err != nil {
		slog.Warn("assistant: remove the one-off logs past their keep", "error", err)
	}
	if err := s.resumeQueue(ctx); err != nil {
		return err
	}
	rows, err := s.cfg.Store.AssistantCards(ctx, "", protocol.AssistantCardPending, protocol.AssistantCardApproved, protocol.AssistantCardRunning)
	if err != nil {
		return fmt.Errorf("assistant: list the open cards: %w", err)
	}
	for _, row := range rows {
		m := s.member(row.MemberID)
		switch row.State {
		case protocol.AssistantCardPending:
			s.expireAt(m, row.ID, row.ExpiresAt)
		case protocol.AssistantCardApproved:
			s.spawn(func() { s.runParked(m, row.ID, s.cfg.Runs.RecoveryReady()) })
		case protocol.AssistantCardRunning:
			// One card that cannot be recorded must not stop the server.
			card, err := cardOf(row)
			if err != nil {
				slog.Warn("assistant: fail the card a restart cut off", "member", row.MemberID, "card", row.ID,
					"error", errors.Join(err, s.fail(m, row.ID, protocol.AssistantCardRunning, restartedWhileRunning)))
				continue
			}
			current, cerr := s.current(ctx, m, row.Generation)
			if cerr != nil {
				// Left running, the next start tries again; one member's store
				// read must not stop the server.
				slog.Warn("assistant: read the conversation of a card a restart cut off; the next start retries", "member", row.MemberID, "card", row.ID, "error", cerr)
				continue
			}
			if !current {
				// A card of a discarded conversation fails without a record in
				// the new one.
				if ferr := s.fail(m, row.ID, protocol.AssistantCardRunning, restartedWhileRunning); ferr != nil {
					slog.Warn("assistant: fail the card a restart cut off", "member", row.MemberID, "card", row.ID, "error", ferr)
				}
				continue
			}
			a := newAction(card.AssistantConfirmation)
			a.ID = cmp.Or(row.ActionID, a.ID)
			a.ConfirmationID, a.Outcome, a.Error, a.FinishedAt = row.ID, protocol.AssistantActionFailed, restartedWhileRunning, time.Now().UTC()
			if err = s.noteOutcome(m.conversation(), m, a, restartedWhileRunning); err != nil {
				slog.Warn("assistant: fail the card a restart cut off", "member", row.MemberID, "card", row.ID, "error", err)
			}
		}
	}
	return s.watchQuestions(ctx)
}

// spawn runs f in the background unless the service is closing, and
// reports whether it does; Close waits for it.
func (s *Service) spawn(f func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return false
	}
	s.wg.Go(f)
	return true
}

// A member's next turn or reset retires the displayed result. The durable
// receipt remains available to the editor for delivery retries.
func (s *Service) clearRecentInstall(ctx context.Context, id domain.MemberID) {
	if s.cfg.Sandbox && s.cfg.Installs != nil {
		if err := s.cfg.Installs.clearRecent(ctx, id); err != nil {
			slog.Warn("assistant: could not retire the previous install result", "member", id)
		}
	}
}
