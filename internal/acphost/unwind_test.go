package acphost

import (
	"errors"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// unwindLog writes a log from one word per item: "u:text" a message of a
// person that starts a turn, "s:text" one steered into it, "a:id" a reply,
// "end" and "cut" a turn's normal and interrupted end, and "reset", "std".
func unwindLog(t *testing.T, script string) (*Log, map[string]int64) {
	t.Helper()
	log, err := OpenLog(filepath.Join(t.TempDir(), "items.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	return log, appendScript(t, log, script)
}

func appendScript(t *testing.T, log *Log, script string) map[string]int64 {
	t.Helper()
	seqs := map[string]int64{}
	add := func(it Item) int64 {
		if err := log.Append(&it); err != nil {
			t.Fatal(err)
		}
		return it.Seq
	}
	for _, word := range strings.Fields(script) {
		kind, name, _ := strings.Cut(word, ":")
		// "go@2" is a second message "go".
		text, _, _ := strings.Cut(name, "@")
		switch kind {
		case "u", "s":
			if kind == "u" {
				add(Item{Kind: KindTurnStart})
			}
			seqs[name] = add(Item{Kind: KindMessage, Message: &Message{Role: "user", MessageID: "user-" + text, Text: text}})
		case "a":
			add(Item{Kind: KindMessage, Message: &Message{Role: "assistant", MessageID: text}})
		case "sub":
			add(Item{Kind: KindMessage, Message: &Message{Role: "assistant", MessageID: text, ParentID: "call"}})
		case "end":
			add(Item{Kind: KindTurnEnd, StopReason: "end_turn"})
		case "cut":
			add(Item{Kind: KindTurnEnd, StopReason: "cancelled"})
		case "reset":
			add(Item{Kind: KindReset})
		case "std":
			add(Item{Kind: KindNotice, Notice: &Notice{Title: SwitchedFromStandard}})
		}
	}
	return seqs
}

func unwindTo(t *testing.T, log *Log, seq int64) int64 {
	t.Helper()
	points, err := UnwindPoints(log, seq)
	if err != nil {
		t.Fatal(err)
	}
	it := Item{Kind: KindUnwind, Unwind: &Unwind{From: points[0].From, Previous: "before"}}
	if err := log.Append(&it); err != nil {
		t.Fatal(err)
	}
	return it.Seq
}

// kept is the text and ids of the messages left in the conversation.
func kept(t *testing.T, log *Log) string {
	t.Helper()
	var words []string
	for before := int64(math.MaxInt64); ; {
		items, err := log.ReadBefore(before, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) == 0 {
			return strings.Join(words, " ")
		}
		for i := len(items) - 1; i >= 0; i-- {
			if m := items[i].Message; m != nil {
				words = append([]string{m.MessageID}, words...)
			}
		}
		before = items[0].Seq
	}
}

func TestUnwindPoints(t *testing.T) {
	for _, tc := range []struct {
		name, script, at string
		want             []UnwindPoint
		refused          string
	}{
		{name: "keeps the last reply before the message", script: "u:one a:r1 sub:r1s end u:two a:r2 end u:three a:r3 end", at: "two",
			want: []UnwindPoint{{MessageID: "r1", Messages: 2}}},
		{name: "the first message leaves nothing to keep", script: "u:one a:r1 end u:two a:r2 end", at: "one",
			want: []UnwindPoint{{Messages: 2}}},
		{name: "a message interrupted before its answer goes too", script: "u:one a:r1 end u:two cut u:three a:r3 end", at: "three",
			want: []UnwindPoint{{MessageID: "r1", Messages: 2}}},
		{name: "an interrupted reply the agent may not hold falls back to the one before", script: "u:one a:r1 end u:two a:r2 cut u:three end", at: "three",
			want: []UnwindPoint{{MessageID: "r2", Messages: 1}, {MessageID: "r1", Messages: 2}}},
		{name: "a new conversation is where it begins", script: "u:one a:r1 end reset u:two a:r2 end", at: "two",
			want: []UnwindPoint{{Messages: 1}}},
		{name: "not after a clear", script: "u:one a:r1 end u:/clear end u:two a:r2 end u:three end", at: "three", refused: "cleared"},
		{name: "a new conversation after a clear", script: "u:/clear end reset u:two a:r2 end", at: "two",
			want: []UnwindPoint{{Messages: 1}}},
		{name: "not across a new conversation", script: "u:one a:r1 end reset u:two end", at: "one", refused: "new conversation"},
		{name: "not to a steered message", script: "u:one a:r1 s:two a:r2 end", at: "two", refused: "running turn"},
		{name: "not over turns Standard hides", script: "u:one a:r1 end std u:two a:r2 end", at: "two", refused: "Standard"},
		{name: "after turns Standard hides", script: "std u:one a:r1 end u:two end", at: "two",
			want: []UnwindPoint{{MessageID: "r1", Messages: 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log, seqs := unwindLog(t, tc.script)
			got, err := UnwindPoints(log, seqs[tc.at])
			if tc.refused != "" {
				if !errors.Is(err, ErrUnwind) || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("points %+v, %v, want refused for %q", got, err, tc.refused)
				}
				return
			}
			if err != nil || len(got) != len(tc.want) {
				t.Fatalf("points %+v, %v, want %+v", got, err, tc.want)
			}
			for i, p := range got {
				if start, _, _ := log.Item(p.From); start.Kind != KindTurnStart {
					t.Fatalf("point %d cuts from a %s, want a turn's start", i, start.Kind)
				}
				if p.MessageID != tc.want[i].MessageID || p.Messages != tc.want[i].Messages {
					t.Fatalf("points %+v, want %+v", got, tc.want)
				}
			}
		})
	}
}

// What an unwind removed stays out of the conversation after a reopen of the
// log, and the undo of the newest unwind brings back what it alone removed.
func TestUnwindHidesUntilUndone(t *testing.T) {
	log, seqs := unwindLog(t, "u:one a:r1 end u:two a:r2 end u:three a:r3 end")
	unwindTo(t, log, seqs["three"])
	appendScript(t, log, "u:four a:r4 end")
	if got := kept(t, log); got != "user-one r1 user-two r2 user-four r4" {
		t.Fatalf("after an unwind the conversation is %q", got)
	}
	if _, err := UnwindPoints(log, seqs["three"]); !errors.Is(err, ErrUnwind) {
		t.Fatalf("unwind to a removed message: %v, want refused", err)
	}
	second := unwindTo(t, log, seqs["two"])
	appendScript(t, log, "reset")
	if got := kept(t, log); got != "user-one r1" {
		t.Fatalf("after a second unwind the conversation is %q", got)
	}
	removed, err := RemovedFrom(log)
	if err != nil || !removed.Prompt("two") || !removed.Prompt("three") || !removed.Prompt("four") || removed.Prompt("one") {
		t.Fatalf("removed %+v, %v, want two, three and four", removed, err)
	}
	undone, err := UndoPoint(log, second)
	if err != nil || undone.Previous != "before" {
		t.Fatalf("undo point %+v, %v", undone, err)
	}
	if err = log.Append(&Item{Kind: KindUnwind, Unwind: &Unwind{From: second, Undo: true, Conversation: "before"}}); err != nil {
		t.Fatal(err)
	}
	if owed := OwedUnwind(log); owed == nil || owed.Conversation != "before" {
		t.Fatalf("the log ends with unwind %+v, want the undo's", owed)
	}
	again, err := OpenLogReadOnly(log.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = again.Close() }()
	for _, l := range []*Log{log, again} {
		if got := kept(t, l); got != "user-one r1 user-two r2 user-four r4" {
			t.Fatalf("after the undo the conversation is %q", got)
		}
	}
	if _, err = UndoPoint(log, second); !errors.Is(err, ErrUnwind) {
		t.Fatalf("a second undo: %v, want refused", err)
	}
}

func TestUndoOnlyUntilTheNextMessage(t *testing.T) {
	log, seqs := unwindLog(t, "u:one a:r1 end u:two a:r2 end")
	at := unwindTo(t, log, seqs["two"])
	appendScript(t, log, "u:three")
	if _, err := UndoPoint(log, at); !errors.Is(err, ErrUnwind) || !strings.Contains(err.Error(), "went on") {
		t.Fatalf("undo after a message: %v, want refused", err)
	}
	if OwedUnwind(log) != nil {
		t.Fatal("an unwind the conversation went on from is still owed")
	}
}

func TestUnwoundConversationsIncludeUndoneOnes(t *testing.T) {
	log, seqs := unwindLog(t, "u:one a:r1 end u:two a:r2 end")
	from := seqs["two"] - 1
	for _, u := range []Unwind{
		{From: from, Conversation: "copy", Previous: "original"},
		{From: seqs["two"] + 3, Undo: true, Conversation: "original", Previous: "copy"},
		{From: from, Conversation: "copy2", Previous: "original"},
	} {
		if err := log.Append(&Item{Kind: KindUnwind, Unwind: &u}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := UnwoundConversations(log)
	slices.Sort(got)
	if got = slices.Compact(got); err != nil || !slices.Equal(got, []string{"copy", "copy2", "original"}) {
		t.Fatalf("conversations %q, %v", got, err)
	}
}

func TestFindSent(t *testing.T) {
	for _, tc := range []struct {
		name, script, at string
		// held is what the agent lists; the message is number want of it.
		held     []string
		want     int
		messages int
		refused  string
	}{
		{name: "its instructions follow a message", script: "u:one end u:two end u:three end", at: "two",
			held: []string{"one\n\nDo this", " two\n\nDo that\n", "three"}, want: 1, messages: 2},
		{name: "the first message", script: "u:one end u:two end", at: "one", held: []string{"one", "two"}, messages: 2},
		{name: "the later of two alike", script: "u:go@1 end u:x end u:go@2 end u:y end", at: "go@2",
			held: []string{"go", "x", "go", "y"}, want: 2, messages: 2},
		{name: "the earlier of two alike", script: "u:go@1 end u:x end u:go@2 end", at: "go@1",
			held: []string{"go", "x", "go"}, messages: 3},
		{name: "a longer word is another message", script: "u:go end u:x end u:gone end", at: "go",
			held: []string{"go", "x", "gone"}, messages: 3},
		{name: "one the agent never took", script: "u:go@1 end u:go@2 cut u:go@3 end", at: "go@3",
			held: []string{"go", "go"}, refused: "2 times and the chat shows it 3 times"},
		{name: "one the agent holds in other words", script: "u:one end u:/greet end", at: "/greet",
			held: []string{"one", "Say hello"}, refused: "0 times"},
		{name: "messages of Standard are in the agent's list", script: "std u:one end u:two end", at: "one",
			held: []string{"before", "one", "two"}, want: 1, messages: 2},
		{name: "not one before a switch", script: "u:one end std u:two end", at: "one", refused: "not part"},
		{name: "not across a new conversation", script: "u:one end reset u:two end", at: "one", refused: "not part"},
		{name: "a new conversation holds none of the earlier one", script: "u:go@1 end reset u:x end u:go@2 end", at: "go@2",
			held: []string{"x", "go"}, want: 1, messages: 1},
		{name: "not to a steered message", script: "u:one s:two end", at: "two", refused: "running turn"},
		{name: "not after a clear", script: "u:one end u:/clear end u:two end", at: "two", refused: "cleared"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log, seqs := unwindLog(t, tc.script)
			sent, err := FindSent(log, seqs[tc.at])
			n := 0
			if err == nil {
				n, err = sent.Find(tc.held)
			}
			if tc.refused != "" {
				if !errors.Is(err, ErrUnwind) || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("found %d, %v, want refused for %q", n, err, tc.refused)
				}
				return
			}
			if err != nil || n != tc.want || sent.Messages != tc.messages {
				t.Fatalf("found %d with %d messages, %v, want %d with %d", n, sent.Messages, err, tc.want, tc.messages)
			}
			if start, _, _ := log.Item(sent.From); start.Kind != KindTurnStart {
				t.Fatalf("cuts from a %s, want a turn's start", start.Kind)
			}
		})
	}
}

// The copy goes on from what the conversation had cost at the message, and a
// message the log cut short is found by the part it holds.
func TestFindSentCostAndLongMessage(t *testing.T) {
	log, _ := unwindLog(t, "u:one end")
	cost := func(usd float64) {
		if err := log.Append(&Item{Kind: KindUsage, Usage: &Usage{Cost: &usd, Currency: "USD"}}); err != nil {
			t.Fatal(err)
		}
	}
	cost(1)
	cost(2)
	if err := log.Append(&Item{Kind: KindTurnStart}); err != nil {
		t.Fatal(err)
	}
	it := Item{Kind: KindMessage, Truncated: true, Message: &Message{Role: "user", Text: "long tex"}}
	if err := log.Append(&it); err != nil {
		t.Fatal(err)
	}
	cost(3)
	sent, err := FindSent(log, it.Seq)
	if err != nil || sent.Cost != 2 {
		t.Fatalf("cost %v, %v, want 2", sent.Cost, err)
	}
	if n, err := sent.Find([]string{"one", "long text"}); err != nil || n != 1 {
		t.Fatalf("found %d, %v, want 1", n, err)
	}
}
