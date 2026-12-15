package tools

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestDashboardRefusalsHoldTheCardCannotShowSentence(t *testing.T) {
	raw, err := os.ReadFile("../../../web/src/lib/assistant-refusals.json")
	if err != nil {
		t.Fatal(err)
	}
	var listed []string
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	method, sentence, _ := strings.Cut(cardCannotShow("daily.example").Message, ": ")
	if method != "daily.example" || !slices.Contains(listed, sentence) {
		t.Fatalf("web/src/lib/assistant-refusals.json = %q holds no %q", listed, sentence)
	}
}
