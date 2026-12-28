package tools

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// roomCaller answers daily.room.message with msg, run.get with run-1, owned
// by m2, and member.list with m1 and m2.
type roomCaller struct {
	fakeCaller
	mu  sync.Mutex
	msg protocol.RoomMessage
}

func (c *roomCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	_, _ = c.fakeCaller.Call(ctx, method, params)
	switch method {
	case protocol.MethodDailyRoomMessage:
		c.mu.Lock()
		defer c.mu.Unlock()
		b, _ := json.Marshal(protocol.DailyRoomMessageResult{Message: c.msg})
		return b, nil
	case protocol.MethodRunGet:
		return json.RawMessage(`{"run":{"id":"run-1","title":"Fix login","task":"t","member_id":"m2"}}`), nil
	case protocol.MethodMemberList:
		return json.RawMessage(`{"members":[{"id":"m1","display_name":"Ada"},{"id":"m2","display_name":"Grace"}]}`), nil
	}
	return c.fakeCaller.Call(ctx, method, params)
}

func roomMessage(author, name string) protocol.RoomMessage {
	return protocol.RoomMessage{ID: "msg-1", RunID: "run-1", ActorID: author, ActorDisplayName: name, Body: "Ship it after the review.\nNot before.",
		Kind: protocol.RoomMessageKind("comment"), State: protocol.RoomMessageState("sent")}
}

// dailyRoomCard dispatches method with params on caller and returns the
// card it raised.
func dailyRoomCard(t *testing.T, caller Caller, method string, params any) (*Server, *protocol.AssistantConfirmation, *protocol.Error) {
	t.Helper()
	var card *protocol.AssistantConfirmation
	s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads, Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
		card = &c
		return nil
	}}
	raw, _ := json.Marshal(params)
	_, perr := s.dispatch(t.Context(), protocol.Request{Method: method, Params: raw})
	return s, card, perr
}

// TestRoomCardsShowMessageAndTeammate: a resolve card shows the message
// whole, who wrote it and the session it is on, names the teammate whose
// session it is, and runs nothing once the message changed; a take-back
// card is only for the member's own message.
func TestRoomCardsShowMessageAndTeammate(t *testing.T) {
	caller := &roomCaller{msg: roomMessage("m2", "Grace")}
	s, card, perr := dailyRoomCard(t, caller, protocol.MethodRunRoomResolve, protocol.RunRoomResolveParams{MessageID: "msg-1", Outcome: protocol.RoomResolutionDeleted})
	if perr != nil || card == nil || card.Daily == nil {
		t.Fatalf("resolve card = %v, %+v", perr, card)
	}
	d := card.Daily
	if d.Target != (protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: "run-1", Label: "Fix login"}) || card.OtherOwner != "Grace" ||
		d.Body == nil || d.Body.Text != "Ship it after the review.\nNot before." ||
		!slices.Contains(d.Lines, protocol.DailyLine{Label: "By", Value: "Grace"}) || !slices.Contains(d.Lines, protocol.DailyLine{Label: "Outcome", Value: "deleted"}) {
		t.Fatalf("resolve card = %+v, owner %q", d, card.OtherOwner)
	}
	if rpcErr := s.Recheck(t.Context(), *card); rpcErr != nil {
		t.Fatalf("recheck of an unchanged message = %v", rpcErr)
	}
	caller.mu.Lock()
	caller.msg.Resolution = protocol.RoomResolutionDone
	caller.mu.Unlock()
	if rpcErr := s.Recheck(t.Context(), *card); rpcErr == nil || !strings.HasPrefix(rpcErr.Message, "Nothing was run:") {
		t.Fatalf("recheck after the message was resolved = %v; want it refused", rpcErr)
	}

	_, card, perr = dailyRoomCard(t, &roomCaller{msg: roomMessage("m2", "Grace")}, protocol.MethodRunRoomTakeBack, protocol.RunRoomTakeBackParams{MessageID: "msg-1"})
	if want := "run.room.take_back: message msg-1 is Grace's; only its author takes it back"; perr == nil || perr.Message != want || card != nil {
		t.Fatalf("take back of a teammate's message = %v, card %+v; want %q", perr, card, want)
	}
	_, card, perr = dailyRoomCard(t, &roomCaller{msg: roomMessage("m1", "Ada")}, protocol.MethodRunRoomTakeBack, protocol.RunRoomTakeBackParams{MessageID: "msg-1"})
	if perr != nil || card == nil || card.Daily.Body == nil || card.Daily.Body.Text != "Ship it after the review.\nNot before." || card.Daily.Target.Label != "Fix login" {
		t.Fatalf("take back of the member's own message = %v, card %+v", perr, card)
	}
}
