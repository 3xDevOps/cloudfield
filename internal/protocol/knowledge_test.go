package protocol

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A go sent back with a directive's wire expiry expires at the same instant.
func TestKnowledgeItemKeepsTheWholeExpiry(t *testing.T) {
	at := time.Date(2026, 12, 5, 10, 0, 0, 750_000_000, time.UTC)
	item := KnowledgeItemFromStore(&store.KnowledgeItem{ExpiresAt: &at})
	back, err := time.Parse(time.RFC3339Nano, *item.ExpiresAt)
	if err != nil || !back.Equal(at) {
		t.Fatalf("expires_at = %q (%v), want %v", *item.ExpiresAt, err, at)
	}
}
