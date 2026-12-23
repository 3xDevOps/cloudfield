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
		kind, text, _ := strings.Cut(word, ":")
		switch kind {
		case "u", "s":
			if kind == "u" {
				add(Item{Kind: KindTurnStart})
			}
			seqs[text] = add(Item{Kind: KindMessage, Message: &Message{Role: "user", MessageID: "user-" + text, Text: text}})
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
