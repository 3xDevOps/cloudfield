package assistant

import (
	"context"
	"testing"
)

// TestShownVersionsAreTheConversations: a question version a read
// returned counts in its conversation only; a reset forgets it.
func TestShownVersionsAreTheConversations(t *testing.T) {
	m := &member{}
	m.conv, m.endConv = context.WithCancel(context.Background())
	shown := memberShown{m}
	shown.Saw("q-1", 3)
	if !shown.Seen("q-1", 3) || shown.Seen("q-1", 2) || shown.Seen("q-2", 3) {
		t.Fatal("seen versions are not the ones read")
	}
	m.mu.Lock()
	m.endConv()
	m.conv, m.endConv = context.WithCancel(context.Background())
	m.mu.Unlock()
	if shown.Seen("q-1", 3) {
		t.Fatal("a version read before a reset counts in the next conversation")
	}
}
