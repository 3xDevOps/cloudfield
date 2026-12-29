package tools

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestMarkedConversationSkipsTheLaunchReplay: in a conversation that read
// outside text, a keyed template.launch goes straight to its card: no
// replay_only call reaches the server, so no launch receipt is reserved,
// and no session is followed before the card is approved.
func TestMarkedConversationSkipsTheLaunchReplay(t *testing.T) {
	caller := &replayCaller{}
	var atCard []string
	var followed []string
	carded := false
	s := &Server{Caller: caller, Member: "m1", Access: true, Marked: func(context.Context) bool { return true },
		Confirm: func(context.Context, protocol.AssistantConfirmation) error {
			carded, atCard = true, append(slices.Clone(caller.launches), followed...)
			return nil
		}, Follow: func(_ context.Context, run string) { followed = append(followed, run) }}
	raw, _ := json.Marshal(protocol.TemplateLaunchParams{WorkspaceID: "ws-1", Name: "triage", Params: map[string]string{"issue": "42"}, IdempotencyKey: "k-done"})
	if _, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodTemplateLaunch, Params: raw}); perr != nil {
		t.Fatal(perr)
	}
	if !carded || len(atCard) != 0 || !slices.Equal(caller.launches, []string{"k-done replay=false"}) {
		t.Fatalf("before the card: %v; launches %v; want no call and no follow before the card, then one launch", atCard, caller.launches)
	}
}
