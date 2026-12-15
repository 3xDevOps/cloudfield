package events

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDashboardListensForTheCardsEvent: the dashboard's event handler
// (web/src/store/sync.ts) handles the event the server sends when a
// member's Assistant cards change, by its exact name, so an open Needs you
// reads a new card at once.
func TestDashboardListensForTheCardsEvent(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "store", "sync.ts"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "case '" + string(TypeAssistantCards) + "':"; !strings.Contains(string(src), want) {
		t.Fatalf("web/src/store/sync.ts has no %q", want)
	}
}
