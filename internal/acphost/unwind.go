package acphost

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	acp "github.com/coder/acp-go-sdk"
)

// Unwind removes the items from From up to its own from the conversation.
// They stay in the log, for a viewer to show and an undo to bring back.
type Unwind struct {
	From int64 `json:"from"`
	// Messages counts the messages sent to the agent among those items.
	Messages int `json:"messages,omitempty"`
	// Undo marks an unwind that takes the newest one back: From is that
	// one's Seq.
	Undo bool `json:"undo,omitempty"`
	// Conversation is the agent session that holds what is left, empty for
	// a new one. Previous is the one it replaces, whose charged cost, when
	// known, was PreviousCost.
	Conversation string   `json:"conversation,omitempty"`
	Previous     string   `json:"previous,omitempty"`
	PreviousCost *float64 `json:"previous_cost,omitempty"`
	// Files are what the unwind restored too, nil when it kept the files.
	Files *Files `json:"files,omitempty"`
}

// Files are git trees of the checkout right before an unwind restored files,
// and of what it restored them to.
type Files struct {
	Before string `json:"before"`
	After  string `json:"after"`
}

// cut is the range of Seqs, to excluded, an unwind removed.
type cut struct{ from, to int64 }

// SwitchedFromStandard titles the notice of a session's switch to Enhanced:
// the log does not hold the turns its agent took in Standard before it.
const SwitchedFromStandard = "Switched from Standard"

// ErrUnwind is an unwind the log does not allow.
var ErrUnwind = errors.New("cannot unwind")

func refuseUnwind(why string) error { return fmt.Errorf("%w: %s", ErrUnwind, why) }

// UnwindPoint is a place to unwind to: the agent's conversation up to and
// including message MessageID of the agent, the items from From on removed.
type UnwindPoint struct {
	MessageID string
	From      int64
	Messages  int
}

// maxUnwindPoints bounds the points UnwindPoints lists. An agent does not keep
// the id of a reply it was interrupted in, or of one it sent without an id.
const maxUnwindPoints = 16

// UnwindPoints are the places to unwind to that remove the message of item
// seq and what follows it, nearest first. A later one also removes messages
// the agent never finished answering. Without a reply to keep, the one point
// has no MessageID: a new conversation.
func UnwindPoints(log *Log, seq int64) ([]UnwindPoint, error) {
	if gone, err := cleared(log); err != nil {
		return nil, err
	} else if gone {
		return nil, refuseUnwind("the conversation was cleared with a command, and the agent cannot copy one after that")
	}
	var points []UnwindPoint
	var from int64
	messages, turnMessages, found, finished := 0, 0, false, false
	fresh := func() ([]UnwindPoint, error) {
		switch {
		case !found:
			return nil, refuseUnwind("the message is not part of the agent's conversation any more")
		case from == 0:
			return nil, refuseUnwind("the message did not start a turn; pick the one that did")
		case len(points) == 0:
			points = []UnwindPoint{{From: from, Messages: messages}}
		}
		return points, nil
	}
	for before := int64(math.MaxInt64); ; {
		items, err := log.ReadBefore(before, 512)
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			return fresh()
		}
		for _, it := range slices.Backward(items) {
			prompt := it.Kind == KindMessage && it.Message != nil && it.Message.Role == "user"
			switch {
			case it.Kind == KindReset:
				if !found {
					return nil, refuseUnwind("the agent started a new conversation after this message")
				}
				return fresh()
			case it.Kind == KindNotice && it.Notice != nil && it.Notice.Title == SwitchedFromStandard:
				if len(points) == 0 {
					return nil, refuseUnwind("the agent took turns in Standard around this message, which Cloudfield cannot tell apart")
				}
				return points, nil
			case prompt:
				if found && from == 0 {
					return nil, refuseUnwind("the message was added to a running turn; pick the one that started it")
				}
				turnMessages++
				found = found || it.Seq == seq
			case it.Kind == KindTurnEnd:
				finished = it.StopReason == "end_turn"
			case it.Kind == KindTurnStart:
				// The agent holds the replies of a turn it finished.
				if finished && len(points) > 0 {
					return points, nil
				}
				if found {
					from = it.Seq
				}
				messages += turnMessages
				turnMessages = 0
			case from != 0 && (it.Kind == KindMessage || it.Kind == KindThought) && it.Message != nil && it.Message.ParentID == "" && it.Message.MessageID != "":
				if n := len(points); n > 0 && points[n-1].MessageID == it.Message.MessageID {
					continue
				}
				points = append(points, UnwindPoint{MessageID: it.Message.MessageID, From: from, Messages: messages})
				if len(points) == maxUnwindPoints {
					return points, nil
				}
			}
		}
		before = items[0].Seq
	}
}

// Sent is a message of the log with what finds it in the agent's own list of
// what people sent, for an agent that gives its messages no id over ACP.
type Sent struct {
	// From and Messages are UnwindPoint's.
	From     int64
	Messages int

	text    string
	partial bool
	// after of the of messages that match text came later.
	after, of int
}

// matches reports whether sent, as the agent holds it, is s's text. Its
// instructions and the attachments of a prompt follow the text there.
func (s Sent) matches(sent string) bool {
	rest, ok := strings.CutPrefix(strings.TrimSpace(sent), s.text)
	next, _ := utf8.DecodeRuneInString(rest)
	return ok && (rest == "" || s.partial || unicode.IsSpace(next))
}

// Find is the index of s among texts, all messages people sent the agent in
// its conversation, oldest first.
func (s Sent) Find(texts []string) (int, error) {
	var at []int
	for i, text := range texts {
		if s.matches(text) {
			at = append(at, i)
		}
	}
	if len(at) != s.of {
		return 0, refuseUnwind(fmt.Sprintf("the agent holds this message %d times and the chat shows it %d times; pick another one", len(at), s.of))
	}
	return at[s.of-1-s.after], nil
}

// FindSent looks up the message of item seq, which must have started a turn of
// the agent's conversation.
func FindSent(log *Log, seq int64) (Sent, error) {
	if gone, err := cleared(log); err != nil {
		return Sent{}, err
	} else if gone {
		return Sent{}, refuseUnwind("the conversation was cleared with a command")
	}
	it, ok, err := log.Item(seq)
	if err != nil {
		return Sent{}, err
	}
	if !ok || it.Kind != KindMessage || it.Message == nil || it.Message.Role != "user" {
		return Sent{}, refuseUnwind("there is no such message")
	}
	s := Sent{text: strings.TrimSpace(it.Message.Text), partial: it.Truncated}
	if s.text == "" {
		return Sent{}, refuseUnwind("the message has no text to find it by; pick another one")
	}
	found := false
	done := func() (Sent, error) {
		switch {
		case !found:
			return Sent{}, refuseUnwind("the message is not part of the agent's conversation any more")
		case s.From == 0:
			return Sent{}, refuseUnwind("the message did not start a turn; pick the one that did")
		}
		return s, nil
	}
	for before := int64(math.MaxInt64); ; {
		items, err := log.ReadBefore(before, 512)
		if err != nil {
			return Sent{}, err
		}
		if len(items) == 0 {
			return done()
		}
		for _, it := range slices.Backward(items) {
			switch {
			case it.Kind == KindReset, it.Kind == KindNotice && it.Notice != nil && it.Notice.Title == SwitchedFromStandard:
				return done()
			case it.Kind == KindMessage && it.Message != nil && it.Message.Role == "user":
				if found && s.From == 0 {
					return Sent{}, refuseUnwind("the message was added to a running turn; pick the one that started it")
				}
				if s.matches(it.Message.Text) {
					s.of++
					if !found && it.Seq != seq {
						s.after++
					}
				}
				if s.From == 0 {
					s.Messages++
				}
				found = found || it.Seq == seq
			case it.Kind == KindTurnStart && found && s.From == 0:
				s.From = it.Seq
			}
		}
		before = items[0].Seq
	}
}

// cleared reports whether a person cleared the agent's conversation from
// within: Claude then goes on in a transcript that its session id, which a
// copy or an undo would open, does not name.
func cleared(log *Log) (bool, error) {
	for before := int64(math.MaxInt64); ; {
		items, err := log.ReadBefore(before, 512)
		if err != nil || len(items) == 0 {
			return false, err
		}
		for _, it := range slices.Backward(items) {
			switch {
			case it.Kind == KindReset:
				return false, nil
			case it.Kind == KindMessage && it.Message != nil && it.Message.Role == "user" && startsAnew(it.Message.Text):
				return true, nil
			}
		}
		before = items[0].Seq
	}
}

// UndoPoint is the unwind of item seq, when it can still be undone: it is the
// newest one, and no turn, agent switch or switch from Standard followed it.
func UndoPoint(log *Log, seq int64) (Unwind, error) {
	it, found, err := log.Item(seq)
	if err != nil {
		return Unwind{}, err
	}
	if !found || it.Unwind == nil || it.Unwind.Undo || LastItem(log, KindUnwind).Seq != seq {
		return Unwind{}, refuseUnwind("there is no unwind to undo")
	}
	since, err := log.ReadAfter(seq, 0)
	if err != nil {
		return Unwind{}, err
	}
	for _, later := range since {
		if later.AgentChange != nil {
			return Unwind{}, refuseUnwind("the session switched agents after this unwind")
		}
		if later.Kind == KindTurnStart || later.Notice != nil && later.Notice.Title == SwitchedFromStandard {
			return Unwind{}, refuseUnwind("the conversation went on since; an unwind can be undone only until the next message")
		}
	}
	return *it.Unwind, nil
}

// FilesAt is the git tree of the checkout at the start of the turn whose item
// from is, empty when none was recorded.
func FilesAt(log *Log, from int64) (string, error) {
	for {
		items, err := log.ReadAfter(from, 512)
		if err != nil || len(items) == 0 {
			return "", err
		}
		for _, it := range items {
			switch it.Kind {
			case KindFiles:
				return it.Tree, nil
			case KindTurnStart:
				return "", nil
			}
		}
		from = items[len(items)-1].Seq
	}
}

// OwedUnwind is the unwind log ends with, nil for none: the conversation it
// names is the session's, whether or not the server recorded that before it
// stopped.
func OwedUnwind(log *Log) *Unwind {
	last, _, _ := log.state()
	if last.Kind != KindUnwind {
		return nil
	}
	it, _, err := log.Item(last.Seq)
	if err != nil {
		return nil
	}
	return it.Unwind
}

// UnwoundConversations are the agent sessions the unwinds of log opened and
// left, undone ones too.
func UnwoundConversations(log *Log) ([]string, error) {
	log.mu.Lock()
	cuts := log.cuts
	log.mu.Unlock()
	var ids []string
	for _, c := range cuts {
		it, _, err := log.Item(c.to)
		if err != nil {
			return nil, err
		}
		if it.Unwind == nil {
			continue
		}
		ids = append(ids, it.Unwind.Conversation, it.Unwind.Previous)
		if it.Unwind.Undo {
			// Its own cut took the place of the one it undid.
			undone, _, err := log.Item(c.from)
			if err != nil {
				return nil, err
			}
			if undone.Unwind != nil {
				ids = append(ids, undone.Unwind.Conversation, undone.Unwind.Previous)
			}
		}
	}
	return ids, nil
}

// EarlierTurn reports whether log's conversation took a turn before its last
// reset, which the agent session opened there knows nothing of.
func EarlierTurn(log *Log) bool {
	reset := LastItem(log, KindReset).Seq
	if reset == 0 {
		return false
	}
	for before := reset; ; {
		items, err := log.ReadBefore(before, 512)
		if err != nil || len(items) == 0 {
			return false
		}
		if slices.ContainsFunc(items, func(it Item) bool { return it.Kind == KindTurnStart }) {
			return true
		}
		before = items[0].Seq
	}
}

// Removed is what the unwinds of a log removed from its conversation.
type Removed struct {
	prompts map[string]bool
	spans   [][2]time.Time
}

// Prompt reports whether text was sent to the agent in a removed message.
func (r Removed) Prompt(text string) bool { return r.prompts[strings.TrimSpace(text)] }

// During reports whether a removed part of the conversation took place at t.
func (r Removed) During(t time.Time) bool {
	return slices.ContainsFunc(r.spans, func(s [2]time.Time) bool { return !t.Before(s[0]) && !t.After(s[1]) })
}

func RemovedFrom(log *Log) (Removed, error) {
	log.mu.Lock()
	cuts := log.cuts
	log.mu.Unlock()
	removed := Removed{prompts: map[string]bool{}}
	for _, c := range cuts {
		var span [2]time.Time
		for next := c.from; next < c.to; {
			items, err := log.ReadAfter(next-1, 512)
			if err != nil {
				return Removed{}, err
			}
			for _, it := range items {
				if it.Seq > c.to {
					break
				}
				if span[0].IsZero() {
					span[0] = it.Time
				}
				span[1] = it.Time
				if m := it.Message; it.Kind == KindMessage && m != nil && m.Role == "user" {
					removed.prompts[strings.TrimSpace(m.Text)] = true
				}
			}
			next = items[len(items)-1].Seq + 1
		}
		removed.spans = append(removed.spans, span)
	}
	return removed, nil
}

// AppendUnwind adds u to the log at path, whose session has closed.
func AppendUnwind(path string, durable bool, u Unwind) error {
	log, err := OpenLogWithDurability(path, durable)
	if err != nil {
		return err
	}
	last, _, _ := log.state()
	return errors.Join(log.Append(&Item{Kind: KindUnwind, Turn: last.Turn, Unwind: &u}), log.Close())
}

// Fork copies the agent's conversation up to and including the first of
// points the agent still holds into a new one, which it returns the id of
// with that point. The session goes on with its own.
func (s *Session) Fork(ctx context.Context, points []UnwindPoint) (string, UnwindPoint, error) {
	if !s.conn.Info().Fork {
		return "", UnwindPoint{}, refuseUnwind("the agent's ACP server cannot copy a conversation; update the agent")
	}
	// A server that does not read the fork point copies the whole
	// conversation, and then takes a message no conversation has.
	_, err := s.conn.fork(ctx, s.cfg.Cwd, s.cfg.MCPServers, rand.Text())
	if err == nil {
		return "", UnwindPoint{}, refuseUnwind("the agent's ACP server cannot copy part of a conversation; update the agent")
	}
	for _, p := range points {
		if !unknownForkPoint(err) {
			break
		}
		var id string
		if id, err = s.conn.fork(ctx, s.cfg.Cwd, s.cfg.MCPServers, p.MessageID); err == nil {
			return id, p, nil
		}
	}
	return "", UnwindPoint{}, err
}

// unknownForkPoint reports the agent's answer that it has no such message.
func unknownForkPoint(err error) bool {
	var refused *acp.RequestError
	return errors.As(err, &agentAnswer{}) && errors.As(err, &refused) && refused.Code == acp.NewInvalidParams(nil).Code
}

// fork asks for a copy of the agent's session up to and including its message
// messageID. ACP itself copies only whole sessions; Claude's and Codex's
// adapters take the message in this field of JetBrains' client.
func (c *Conn) fork(ctx context.Context, cwd string, mcp []acp.McpServer, messageID string) (string, error) {
	res, err := call[sessionResult](c, ctx, "session/fork", map[string]any{
		"sessionId": c.SessionID(), "cwd": cwd, "mcpServers": nonNil(mcp),
		"_meta": map[string]any{"jetbrains": map[string]any{"air": map[string]any{"fork": map[string]any{"version": 1, "messageId": messageID}}}},
	})
	if err == nil && (res.SessionID == "" || res.SessionID == c.SessionID()) {
		err = errors.New("acphost: session/fork returned no new session")
	}
	return res.SessionID, err
}
