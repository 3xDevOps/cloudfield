package scheduler

import (
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/acphost"
)

func TestLastMessagesJoinsSegmentsAndSkipsSubagentsAndThoughts(t *testing.T) {
	t.Parallel()
	msg := func(role, id, parent, text string) acphost.Item {
		return acphost.Item{Kind: acphost.KindMessage, Message: &acphost.Message{Role: role, MessageID: id, ParentID: parent, Text: text}}
	}
	items := []acphost.Item{
		msg("user", "u1", "", "Fix the flaky upload test"),
		msg("assistant", "a1", "", "Looking at "),
		{Kind: acphost.KindThought, Message: &acphost.Message{Role: "assistant", MessageID: "t1", Text: "private reasoning"}},
		msg("assistant", "s1", "tool-1", "subagent chatter"),
		msg("assistant", "a1", "", "the retry loop."),
		msg("user", "u2", "", strings.Repeat("x", briefMessageText+10)),
	}
	got := lastMessages(items, 10)
	want := []string{"Person: Fix the flaky upload test", "Agent: Looking at the retry loop.", "Person: " + strings.Repeat("x", briefMessageText) + " […]"}
	if !slices.Equal(got, want) {
		t.Fatalf("lastMessages = %q, want %q", got, want)
	}
	if got := lastMessages(items, 1); len(got) != 1 || !strings.HasPrefix(got[0], "Person: xxx") {
		t.Fatalf("lastMessages(1) = %q, want only the newest message", got)
	}
}
