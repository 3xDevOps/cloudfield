package push

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	cardSource = "card"
	cardTitle  = "Assistant asks for approval"
	// cardDecidedTitle heads the quiet replacement of a card's push once
	// it is decided anywhere.
	cardDecidedTitle = "Assistant card"
	// CardLink opens the dashboard with the assistant panel, where the
	// card and its Always options are.
	CardLink = "/?assistant=1"
)

// Card is a pending assistant card as its push shows it. Private means
// Summary only says what kind of action it is: the card's own text holds a
// saved preference.
type Card struct {
	ID        string
	Summary   string
	CreatedAt time.Time
	Private   bool
	// SaysWhy means a private Summary already says what waits and why, so
	// the push shows it as it is.
	SaysWhy bool
}

// Cards is what the assistant knows about a member's approval cards.
// CardState is a card's state and its summary as a push may show it, both
// empty for a card the member does not have.
type Cards interface {
	PendingCards(ctx context.Context, member domain.MemberID) ([]Card, error)
	CardState(ctx context.Context, member domain.MemberID, id string) (state, summary string, err error)
}

// waitingItem is what a member's devices are told of once and have withdrawn
// when it ends: an assistant card, or a message that mentions them. id is
// the card's own, or the mention's topic.
type waitingItem struct {
	id    string
	since time.Time
	push  Message
	// source, kind and line are its digest item's Source, Kind and Body.
	source, kind, line string
}

// announced is what a push told a member of: pushed when it has a
// notification of its own, and what that showed, which only the server that
// sent it knows.
type announced struct {
	pushed bool
	shown  Message
}

var outcomes = map[string]string{
	protocol.AssistantCardApproved: "Approved", protocol.AssistantCardRunning: "Approved",
	protocol.AssistantCardSucceeded: "Approved", protocol.AssistantCardFailed: "Approved",
	protocol.AssistantCardDeclined: "Declined", protocol.AssistantCardExpired: "Expired",
}

func cardLink(id string) string { return CardLink + "&card=" + url.QueryEscape(id) }

// cardBody is what a card's push says: its summary, cut at a word to fit
// one push with a pointer to the rest, and what a private one needs.
func cardBody(c Card) string {
	if c.Private && !c.SaysWhy {
		return c.Summary + ". Open to review."
	}
	if c.Private {
		return c.Summary
	}
	if utf8.RuneCountInString(c.Summary) <= maxBodyRunes {
		return c.Summary
	}
	const rest = "… Open to read the rest."
	cut := []rune(c.Summary)[:maxBodyRunes-utf8.RuneCountInString(rest)]
	if i := strings.LastIndex(string(cut), " "); i > 0 {
		return strings.TrimRight(string(cut)[:i], " ,;:") + rest
	}
	return string(cut) + rest
}

// waitingPushes is, per member, what was announced, and a lock that keeps
// those pushes in order without holding up other members'. held marks a
// member for whom what waits is read again on a timer. mu guards the maps
// themselves.
type waitingPushes struct {
	mu      sync.Mutex
	known   map[domain.MemberID]map[string]announced
	held    map[domain.MemberID]bool
	members map[domain.MemberID]*sync.Mutex
}

// UseCards announces members' assistant cards to their devices. Call it
// before Start.
func (s *Service) UseCards(cards Cards) { s.cards = cards }

func cardTopic(id string) string { return "card:" + id }

func waitingTopic(id string) string {
	if isMention(id) {
		return id
	}
	return cardTopic(id)
}

// waitingFor is what member's devices are to be told of now: their cards to
// decide, and the newest mentions they have not seen. ids has the id of all
// that waits: an older mention still does, and was told of already or will be
// once it is among the newest.
func (s *Service) waitingFor(ctx context.Context, member domain.MemberID) (out []waitingItem, ids map[string]bool, err error) {
	out, ids, err = s.mentions(ctx, member)
	if err != nil || s.cards == nil {
		return out, ids, err
	}
	cards, err := s.cards.PendingCards(ctx, member)
	if err != nil {
		return nil, nil, err
	}
	for _, c := range cards {
		// The push offers Review and Decline only when it shows the whole
		// summary; a private or long one opens the card instead. Approving
		// is always done on the card itself.
		m := Message{Title: cardTitle, Body: cardBody(c), URL: cardLink(c.ID), Topic: cardTopic(c.ID), Urgent: true}
		if !c.Private && utf8.RuneCountInString(c.Summary) <= maxBodyRunes {
			m.Card = c.ID
		}
		out = append(out, waitingItem{id: c.ID, since: c.CreatedAt, push: m, source: cardSource, kind: KindCard, line: c.Summary})
		ids[c.ID] = true
	}
	return out, ids, nil
}

// checkEveryone reads what waits for each member: something may wait that no
// server told them of, or a push of the server before this one may need
// withdrawing.
func (s *Service) checkEveryone(ctx context.Context) {
	members, err := s.store.ListMembers(ctx)
	if err != nil {
		slog.Warn("push: list the members something may wait for", "error", err)
		return
	}
	for _, m := range members {
		s.waitingChanged(ctx, m.ID)
	}
}

// knownWaiting is member's lock and what was announced to them, which only
// its holder reads or changes.
func (s *Service) knownWaiting(member domain.MemberID) (*sync.Mutex, map[string]announced) {
	s.waitingPushes.mu.Lock()
	defer s.waitingPushes.mu.Unlock()
	if s.waitingPushes.members[member] == nil {
		s.waitingPushes.members[member] = &sync.Mutex{}
		s.waitingPushes.known[member] = map[string]announced{}
	}
	return s.waitingPushes.members[member], s.waitingPushes.known[member]
}

// waitingChanged withdraws the pushes of what no longer waits for member,
// and pushes what is new once they have left every dashboard alone, as needs
// wait.
func (s *Service) waitingChanged(ctx context.Context, member domain.MemberID) {
	lock, known := s.knownWaiting(member)
	lock.Lock()
	defer lock.Unlock()
	stored, err := s.store.PushedCards(ctx)
	var (
		pending []waitingItem
		waits   map[string]bool
	)
	if err == nil {
		pending, waits, err = s.waitingFor(ctx, member)
	}
	if err != nil {
		slog.Warn("push: read a member's cards and mentions; trying again later", "member", member, "in", retry, "error", err)
		s.waitingAgain(ctx, member, retry)
		return
	}
	// The store alone knows what a server before this one told them of, and
	// what an account merged into theirs was told of.
	for id, own := range stored[member] {
		// Without the assistant nothing says how a card ended.
		if _, ok := known[id]; !ok && (s.cards != nil || isMention(id)) {
			known[id] = announced{pushed: own}
		}
	}
	for id, a := range known {
		if waits[id] {
			continue
		}
		topic := waitingTopic(id)
		s.unjoin(ctx, topic, member)
		// A summary that took over the notification was updated by unjoin; a
		// clear would hide the rest of it.
		if a.pushed && !s.Summarizes(member, topic) {
			if err := s.withdrawWaiting(ctx, member, id, a.shown); err != nil {
				slog.Warn("push: withdraw the notification of a card or mention; trying again later", "member", member, "id", id, "in", retry, "error", err)
				s.waitingAgain(ctx, member, retry)
				continue
			}
		}
		if err := s.store.DeletePushedCard(ctx, member, id); err != nil {
			slog.Warn("push: forget an announced card or mention", "member", member, "id", id, "error", err)
		}
		delete(known, id)
	}
	if wait := s.freeAt(member).Sub(s.now()); wait > 0 {
		s.waitingAgain(ctx, member, wait)
		return
	}
	for _, w := range pending {
		if _, ok := known[w.id]; ok {
			continue
		}
		pushed, err := s.announce(ctx, member, w)
		if err != nil {
			slog.Warn("push: announce a card or mention; trying again later", "member", member, "id", w.id, "in", retry, "error", err)
			s.waitingAgain(ctx, member, retry)
			continue
		}
		known[w.id] = announced{pushed: pushed, shown: w.push}
		// What was told is recorded even when the server is stopping, so the
		// next start withdraws its push and tells of it no more.
		if err := s.store.AddPushedCard(context.WithoutCancel(ctx), member, w.id, pushed); err != nil {
			slog.Warn("push: record an announced card or mention", "member", member, "id", w.id, "error", err)
		}
	}
}

// waitingAgain has what waits for member read again after wait, once however
// often it is asked meanwhile: it waits for the member to leave the
// dashboard, or a read, push or withdrawal failed.
func (s *Service) waitingAgain(ctx context.Context, member domain.MemberID, wait time.Duration) {
	s.waitingPushes.mu.Lock()
	defer s.waitingPushes.mu.Unlock()
	if s.waitingPushes.held[member] {
		return
	}
	s.waitingPushes.held[member] = true
	time.AfterFunc(wait, func() {
		s.waitingPushes.mu.Lock()
		delete(s.waitingPushes.held, member)
		s.waitingPushes.mu.Unlock()
		if ctx.Err() == nil {
			s.waitingChanged(ctx, member)
		}
	})
}

// withdrawWaiting quietly replaces the notification of what ended, which
// showed shown: a mention's as a need's that ended, a card's with how it was
// decided and its summary.
func (s *Service) withdrawWaiting(ctx context.Context, member domain.MemberID, id string, shown Message) error {
	m := Message{Title: cmp.Or(shown.Title, "Mention"), URL: shown.URL, Topic: id, Clear: true}
	if !isMention(id) {
		state, summary, err := s.cards.CardState(ctx, member, id)
		if err != nil {
			return err
		}
		body := cmp.Or(outcomes[state], "Withdrawn")
		if summary = cmp.Or(shown.Body, summary); summary != "" {
			body += ": " + summary
		}
		m = Message{Title: cardDecidedTitle, Body: body, URL: cardLink(id), Topic: cardTopic(id), Clear: true}
	}
	results, err := s.Deliver(ctx, member, m)
	if failed(results, err) {
		return errors.Join(err, deviceErrors(results))
	}
	return nil
}

// announce pushes w, or queues it for the digest quiet hours send, and
// reports whether it has a notification of its own: one joined to a burst's
// summary has none to withdraw.
func (s *Service) announce(ctx context.Context, member domain.MemberID, w waitingItem) (bool, error) {
	prefs, err := s.store.GetNotifyPrefs(ctx, member)
	if err != nil {
		return false, err
	}
	// As for a session's need: routed as of when it was raised and as of
	// now, the later route winning.
	now := s.now()
	route := RouteOf(prefs, w.kind, now)
	if w.since.Before(now) {
		route = max(route, RouteOf(prefs, w.kind, w.since))
	}
	if route != RouteNow {
		return false, s.Queue(ctx, &store.DigestItem{
			MemberID: member, Source: w.source, Key: w.id, Kind: w.kind, Title: w.push.Title, Body: w.line,
			URL: w.push.URL, Overnight: route == RouteOvernight, CreatedAt: s.now(),
		})
	}
	results, joined, err := s.Push(ctx, member, w.push, true)
	if failed(results, err) {
		return !joined, errors.Join(err, deviceErrors(results))
	}
	return !joined, nil
}

// waitingDigest settles cards and mentions queued for a digest: one is worth
// telling while it still waits.
type waitingDigest struct{ s *Service }

func (w waitingDigest) Stale(ctx context.Context, item *store.DigestItem) (string, error) {
	if item.Source == cardSource && w.s.cards == nil {
		return "", nil
	}
	_, waits, err := w.s.waitingFor(ctx, item.MemberID)
	if err != nil {
		return "", err
	}
	if waits[item.Key] {
		return "", nil
	}
	return "Decided or seen before the digest was sent", nil
}

func (waitingDigest) Sent(context.Context, *store.DigestItem, []DeviceResult, error, bool) error {
	return nil
}
func (waitingDigest) Dropped(context.Context, *store.DigestItem, string) error { return nil }
