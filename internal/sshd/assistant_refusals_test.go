package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// assistantRefusals reads the dashboard's list of whole refusal sentences,
// on which it offers no Retry.
func assistantRefusals(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile("../../web/src/lib/assistant-refusals.json")
	if err != nil {
		t.Fatal(err)
	}
	var sentences []string
	if err := json.Unmarshal(raw, &sentences); err != nil {
		t.Fatal(err)
	}
	return sentences
}

func TestDashboardRefusalsAreTheServerSentences(t *testing.T) {
	const method = "daily.example"
	ctx := context.WithValue(context.Background(), assistantCallKey{}, true)
	_, fromCard := (&Server{}).approvedCard(ctx, "", method, nil)
	var sent []string
	for _, message := range []string{
		fmt.Sprintf(secretShown, method),
		cannotShow(method).Message,
		personOnly().Message,
		(&Server{}).cardCall(ctx, "", method, nil).Message,
		fromCard.Message,
	} {
		_, sentence, ok := strings.Cut(message, ": ")
		if !ok {
			t.Fatalf("refusal %q has no method prefix", message)
		}
		sent = append(sent, sentence)
	}
	listed := assistantRefusals(t)
	slices.Sort(sent)
	sent = slices.Compact(sent)
	slices.Sort(listed)
	if !slices.Equal(sent, listed) {
		t.Fatalf("web/src/lib/assistant-refusals.json = %q, the server sends %q", listed, sent)
	}
}
