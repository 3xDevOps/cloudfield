package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/memfile"
	"github.com/cloudfield-ai/cloudfield/internal/preference"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	// maxConnectorCard is the longest card text a connector is shown to
	// decide; a longer card is decided only in Cloudfield.
	maxConnectorCard = 2000
	// maxConnectorReply caps the reply a connector turn returns, in bytes.
	maxConnectorReply = 4 << 10

	preferenceWithheld = "[preference withheld]"
	memoryWithheld     = "[memory withheld]"
	// MemoryReadReply is what a connector gets for a reply or a card of a
	// conversation that read the member's memory.
	MemoryReadReply = "This conversation has read your memory, so the reply is shown only in Cloudfield."
)

// ConnectorCard is a card as a connector is shown it: Text is its FullText,
// which the connector must echo to decide it. CloudfieldOnly is set when the card is too long, shows a saved
// preference, or is hidden from connectors; Text is empty then.
type ConnectorCard struct {
	Card
	Text           string
	CloudfieldOnly bool
}

// GrantCard returns the member's pending card id when a turn that grant's
// connector sent raised it, and ErrNoConfirmation for any other card: one
// of another door, another grant, or one already decided.
func (s *Service) GrantCard(ctx context.Context, member domain.MemberID, grant, id string) (ConnectorCard, error) {
	c, err := s.Card(ctx, member, id)
	if err != nil {
		return ConnectorCard{}, err
	}
	missing := fmt.Errorf("%w: %s", ErrNoConfirmation, id)
	if grant == "" || c.Origin.Door != protocol.AssistantDoorConnector || c.Origin.Grant != grant || c.State != protocol.AssistantCardPending {
		return ConnectorCard{}, missing
	}
	raised, err := s.grantRaised(ctx, member, grant, id)
	if err != nil {
		return ConnectorCard{}, err
	}
	if !raised {
		return ConnectorCard{}, missing
	}
	return s.connectorCard(ctx, member, c)
}

// grantRaised reports whether a queue entry grant's connector sent raised
// card id: a card's origin alone could come from a turn the connector did
// not send.
func (s *Service) grantRaised(ctx context.Context, member domain.MemberID, grant, id string) (bool, error) {
	rows, err := s.cfg.Store.AssistantQueue(ctx, member)
	if err != nil {
		return false, fmt.Errorf("assistant: list the queued prompts: %w", err)
	}
	for _, row := range rows {
		if !slices.Contains(row.Cards, id) {
			continue
		}
		e, err := entryOf(row)
		if err != nil {
			return false, err
		}
		return e.Origin.Door == protocol.AssistantDoorConnector && e.Origin.Grant == grant, nil
	}
	return false, nil
}

func (s *Service) connectorCard(ctx context.Context, member domain.MemberID, c Card) (ConnectorCard, error) {
	if c.PrivateRead != "" || c.ConnectorHidden {
		return ConnectorCard{Card: c, CloudfieldOnly: true}, nil
	}
	text := c.FullText()
	prefs, err := s.savedPreferences(ctx, member)
	if err != nil {
		return ConnectorCard{}, err
	}
	shows := showsAny(prefs, c.shownValues())
	// The full text's lines are its fields; a summary that holds a line
	// break could show a field the call does not send.
	hidden := oneLine(c.Summary) != c.Summary ||
		strings.ContainsFunc(text, func(r rune) bool { return r != '\n' && r != ' ' && !unicode.IsPrint(r) })
	if c.Method == protocol.MethodAssistantForget || c.AskedBy != nil || shows || hidden || utf8.RuneCountInString(text) > maxConnectorCard {
		return ConnectorCard{Card: c, CloudfieldOnly: true}, nil
	}
	return ConnectorCard{Card: c, Text: text}, nil
}

// liveOrigin is o with its connector grant's scopes as they are now. A
// grant that was revoked or no longer acts for the member fails, so a
// waiting prompt does not run, and a call does not pass, on scopes it lost.
func (s *Service) liveOrigin(ctx context.Context, member domain.MemberID, o Origin) (Origin, error) {
	if o.Door != protocol.AssistantDoorConnector || s.cfg.ConnectorGrant == nil {
		return o, nil
	}
	scopes, err := s.cfg.ConnectorGrant(ctx, member, o.Grant)
	if err != nil {
		return o, fmt.Errorf("assistant: %s connector %s: %w", o.Client, o.Grant, err)
	}
	o.Scopes = scopes
	return o, nil
}

// shownValues is everything c's full text shows, as the call sends it
// rather than escaped or quoted: the summary, the stated reason and
// rendered task, and each key, string, number and boolean in the params at
// any depth, so neither an escape nor nesting can split a preference's
// words.
func (c Card) shownValues() string {
	values := []string{c.Summary, c.Reason, c.Task}
	var params any
	dec := json.NewDecoder(bytes.NewReader(c.Params))
	dec.UseNumber()
	_ = dec.Decode(&params)
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			values = append(values, v)
		case json.Number:
			values = append(values, v.String())
		case bool:
			values = append(values, strconv.FormatBool(v))
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			for key, item := range v {
				values = append(values, key)
				walk(item)
			}
		}
	}
	walk(params)
	return strings.Join(values, "\n")
}

// showsAny reports whether text holds one of runs word for word.
func showsAny(runs [][]preference.Word, text string) bool {
	words := preference.Words(clean(text))
	for _, p := range runs {
		if preference.Index(words, p) >= 0 {
			return true
		}
	}
	return false
}

func (s *Service) savedPreferences(ctx context.Context, member domain.MemberID) ([][]preference.Word, error) {
	if s.cfg.Preferences == nil {
		return nil, nil
	}
	// A disabled preference keeps its text, which earlier turns may have read.
	listed, err := s.cfg.Preferences.List(ctx, member, protocol.PreferenceListParams{IncludeDisabled: true})
	if err != nil {
		return nil, fmt.Errorf("assistant: read the saved preferences: %w", err)
	}
	out := make([][]preference.Word, 0, len(listed.Preferences))
	for _, p := range listed.Preferences {
		if w := preference.Words(clean(p.Text)); len(w) > 0 {
			out = append(out, w)
		}
	}
	return out, nil
}

// ConnectorReply is a connector turn's reply as the connector gets it: each
// run of words matching a saved preference replaced, then cut to
// maxConnectorReply bytes with a note of where. A conversation whose
// memory tools returned an entry gives only MemoryReadReply, and each run
// of a rule's words or a title the index lists is replaced too, also after
// memory is switched off again.
func (s *Service) ConnectorReply(ctx context.Context, member domain.MemberID, reply string) (string, error) {
	prefs, err := s.savedPreferences(ctx, member)
	if err != nil {
		return "", err
	}
	runs := []withheldRuns{{prefs, preferenceWithheld}}
	if !s.cfg.MemoryNeverOn {
		read, rerr := s.cfg.Store.MemoryRead(ctx, member)
		if rerr != nil {
			return "", fmt.Errorf("assistant: read the memory mark: %w", rerr)
		}
		if read {
			return MemoryReadReply, nil
		}
		memory, merr := s.memoryWords(ctx, member)
		if merr != nil {
			return "", merr
		}
		runs = append(runs, withheldRuns{memory, memoryWithheld})
	}
	reply = clean(reply)
	words := preference.Words(reply)
	// Every match is withheld, overlapping ones as one span under the
	// first marker that matched, so no part of one shows next to it.
	marker := make([]string, len(words))
	for i := range words {
		for _, r := range runs {
			for _, p := range r.words {
				if preference.Index(words[i:min(i+len(p), len(words))], p) != 0 {
					continue
				}
				for j := i; j < i+len(p); j++ {
					if marker[j] == "" {
						marker[j] = r.marker
					}
				}
			}
		}
	}
	var out strings.Builder
	last := 0
	for i := 0; i < len(words); i++ {
		if marker[i] == "" {
			continue
		}
		j := i
		for j+1 < len(words) && marker[j+1] != "" {
			j++
		}
		out.WriteString(reply[last:words[i].Start] + marker[i])
		last, i = words[j].End, j
	}
	out.WriteString(reply[last:])
	reply = out.String()
	if len(reply) <= maxConnectorReply {
		return reply, nil
	}
	note := fmt.Sprintf("\n[reply cut here, at byte %%d of %d]", len(reply))
	end := maxConnectorReply - len(fmt.Sprintf(note, maxConnectorReply))
	for !utf8.RuneStart(reply[end]) {
		end--
	}
	return reply[:end] + fmt.Sprintf(note, end), nil
}

type withheldRuns struct {
	words  [][]preference.Word
	marker string
}

// memoryWords are the words of each of the member's rules that keeps them
// and each title the index lists.
func (s *Service) memoryWords(ctx context.Context, member domain.MemberID) ([][]preference.Word, error) {
	var texts []string
	if s.cfg.Rules != nil {
		rules, err := s.cfg.Rules.ListMemberRules(ctx, member, store.RuleList{View: "all"})
		if err != nil {
			return nil, fmt.Errorf("assistant: read the rules: %w", err)
		}
		for _, r := range rules {
			texts = append(texts, r.Words)
		}
	}
	if s.memory != nil {
		entries, err := s.memory.entries(ctx, member)
		if err != nil {
			return nil, err
		}
		workspaces, err := s.memory.workspaces(ctx, member)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			texts = append(texts, memfile.ListedTitle(e, workspaces))
		}
	}
	out := make([][]preference.Word, 0, len(texts))
	for _, t := range texts {
		if w := preference.Words(clean(t)); len(w) > 0 {
			out = append(out, w)
		}
	}
	return out, nil
}

// clean is text in the form preferences are compared in, NFKC without
// format or control characters, with its whitespace kept.
func clean(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) || (unicode.IsControl(r) && !unicode.IsSpace(r)) {
			return -1
		}
		return r
	}, norm.NFKC.String(text))
}

// turnView is the member's view context for the turn running: none in a
// connector turn, whose reply leaves Cloudfield.
func (s *Service) turnView(m *member) protocol.AssistantViewContextResult {
	if origin, _ := m.turn(); origin.Door == protocol.AssistantDoorConnector {
		return protocol.AssistantViewContextResult{}
	}
	return s.View(m.id, time.Now())
}

// GrantTurn returns the member's newest queued or running entry with text
// that grant's connector sent since, so a host's retry of a keyless prompt
// reaches it, even across a restart; ok is false when there is none.
func (s *Service) GrantTurn(ctx context.Context, member domain.MemberID, grant, text string, since time.Time) (e Entry, ok bool, err error) {
	rows, err := s.cfg.Store.AssistantQueue(ctx, member, protocol.AssistantQueueQueued, protocol.AssistantQueueRunning)
	if err != nil {
		return Entry{}, false, fmt.Errorf("assistant: list the queued prompts: %w", err)
	}
	for _, row := range slices.Backward(rows) {
		if row.Text != text || row.CreatedAt.Before(since) {
			continue
		}
		if e, err = entryOf(row); err != nil {
			return Entry{}, false, err
		}
		if e.Origin.Door == protocol.AssistantDoorConnector && e.Origin.Grant == grant {
			return e, true, nil
		}
	}
	return Entry{}, false, nil
}

// grantGate refuses the calls that pass without a card, the reversible
// ones, in a connector turn whose grant was revoked, no longer acts for the
// member, or does not cover the method, and every one no running turn
// vouches for. A call the approver passed, such as
// a relaying watch whose card was approved, is held and goes through: the
// approver judged it, and the turn running when a parked card runs may be
// another. One passed in a conversation a reset discarded since does not
// run, and its card is withdrawn.
type grantGate struct {
	tools.Caller
	s *Service
	m *member
}

func (g grantGate) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if !tools.Reversible(method) {
		return g.Caller.Call(ctx, method, params)
	}
	origin, entry := g.m.turn()
	if b, ok := boundOneOff(ctx); ok {
		origin, entry = b.Origin, ""
	}
	if origin.Door == protocol.AssistantDoorWake {
		c := protocol.AssistantConfirmation{Method: method, Params: params}
		var pe *protocol.Error
		if err := g.s.wakeGate(ctx, g.m, &c, origin); !errors.As(err, &pe) {
			pe = &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("%s was not run: %v", method, err)}
		}
		return nil, pe
	}
	ended := g.m.actions.ended(method, params)
	for _, held := range ended {
		if err := g.s.endCard(g.m, held.action.ConfirmationID); err != nil {
			slog.Warn("assistant: withdraw the card of a discarded conversation", "member", g.m.id, "card", held.action.ConfirmationID, "error", err)
		}
	}
	if !g.m.actions.holds(method, params) {
		if len(ended) > 0 {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + " was not run: " + errConversationEnded.Error() + " before it ran"}
		}
		live, err := g.s.liveOrigin(ctx, g.m.id, origin)
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + " was not run: " + err.Error()}
		}
		d, err := g.s.authority(ctx, grant.Call{Origin: live.ForGrant(entry != ""), Member: g.m.id, Method: method, Params: params})
		if err != nil {
			slog.Warn("assistant: no grant decision, so no grant passes the call", "member", g.m.id, "method", method, "error", err)
		}
		switch d.Kind {
		case grant.CardOnly:
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
				"%s was not run: %s connector %s may not call it; ask the member to do it in Cloudfield", method, live.Client, live.Grant)}
		case grant.Park, grant.Refuse:
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + " was not run: " + d.Reason}
		}
	}
	return g.Caller.Call(ctx, method, params)
}

// authority is grant.Decide, except that a call no running turn vouches for
// is unattended for every member, not only one who uses grants.
func (s *Service) authority(ctx context.Context, c grant.Call) (grant.Decision, error) {
	if !c.Origin.Running {
		return s.grants.Unattended(ctx, c)
	}
	return s.grants.Decide(ctx, c)
}

// ended removes and returns the actions held for a call with method and
// params whose conversation a reset discarded before the call ran.
func (h *heldActions) ended(method string, params json.RawMessage) []heldAction {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := method + "\x00" + string(params)
	var out []heldAction
	kept := slices.DeleteFunc(h.held[key], func(a heldAction) bool {
		discarded := a.conv.Err() != nil
		if discarded {
			out = append(out, a)
		}
		return discarded
	})
	if len(kept) == 0 {
		delete(h.held, key)
	} else {
		h.held[key] = kept
	}
	return out
}

// holds reports whether a call with method and params was passed and has
// not run yet.
func (h *heldActions) holds(method string, params json.RawMessage) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.ContainsFunc(h.held[method+"\x00"+string(params)], func(a heldAction) bool { return a.conv.Err() == nil })
}
