package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// serverCards answers the server's card reads with card, and every other
// read as fakeCaller does.
type serverCards struct {
	fakeCaller
	card   protocol.DailyCard
	pinned json.RawMessage
}

func (c *serverCards) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	switch method {
	case protocol.MethodDailyCheckoutCard:
		raw, _ := json.Marshal(protocol.DailyCheckoutCardResult{Params: c.pinned, Card: c.card})
		if _, perr := c.fakeCaller.Call(ctx, method, params); perr != nil {
			return nil, perr
		}
		return raw, nil
	case protocol.MethodDailyAdminCard:
		raw, _ := json.Marshal(c.card)
		if _, perr := c.fakeCaller.Call(ctx, method, params); perr != nil {
			return nil, perr
		}
		return raw, nil
	}
	return c.fakeCaller.Call(ctx, method, params)
}

var checkoutEditCard = protocol.DailyCard{
	Title:   "Edit a.txt",
	Target:  protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: "run-1", Label: "Fix login"},
	Lines:   []protocol.DailyLine{{Label: "Session", Value: "Fix login (Grace's)"}, {Label: "File", Value: "a.txt"}},
	Body:    &protocol.DailyBody{Kind: protocol.DailyBodyDiff, Label: "Diff", Text: "--- a/a.txt\n+++ b/a.txt\n@@ -1,3 +1,3 @@\n one\n-two\n+2\n three\n"},
	Facts:   []protocol.DailyFact{{Name: "file_sha256", Label: "SHA-256 of a.txt", Value: "0123"}},
	Confirm: "Save edit",
}

const checkoutEditPinned = `{"action":"write","run_id":"run-1","path":"a.txt","edits":[{"old":"two\n","new":"2\n"}],"pin":{"files":[{"path":"a.txt","sha256":"0123"}],"after_sha256":"4567"}}`

func init() {
	dailyCases[protocol.MethodDailyCheckoutChange] = dailyCase{
		params: protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutWrite, RunID: "run-1", Path: "a.txt", Edits: []protocol.DailyEdit{{Old: "two\n", New: "2\n"}}},
		caller: &serverCards{card: checkoutEditCard, pinned: json.RawMessage(checkoutEditPinned)},
		want:   checkoutEditCard,
	}
}

// The card keeps the server's diff byte for byte, and the call carries the
// params the server pinned to it, whatever pin the assistant sent.
func TestDailyCheckoutCardShowsWholeDiff(t *testing.T) {
	caller := &serverCards{card: checkoutEditCard, pinned: json.RawMessage(checkoutEditPinned)}
	s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true}
	params := `{"action":"write","run_id":"run-1","path":"a.txt","edits":[{"old":"two\n","new":"2\n"}],"pin":{"after_sha256":"forged"}}`
	c := protocol.AssistantConfirmation{Method: protocol.MethodDailyCheckoutChange, Params: json.RawMessage(params)}
	if rpcErr := s.Summarize(t.Context(), &c); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if c.Daily == nil || c.Daily.Body.Text != checkoutEditCard.Body.Text {
		t.Fatalf("card = %+v, want the server's diff", c.Daily)
	}
	if string(c.Params) != checkoutEditPinned {
		t.Fatalf("params = %s, want the server's pinned params", c.Params)
	}
	if !c.OtherMember || c.OtherOwner != "Grace" {
		t.Fatalf("card on Grace's session: other member %v %q", c.OtherMember, c.OtherOwner)
	}
	var sent protocol.DailyCheckoutParams
	if err := json.Unmarshal(caller.params[protocol.MethodDailyCheckoutCard], &sent); err != nil || sent.Pin != nil {
		t.Fatalf("card read with %s (%v), want no pin", caller.params[protocol.MethodDailyCheckoutCard], err)
	}
}
