package sshd

import (
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestDailyRoomMessageAnswersOnlyTheAssistantWithActions: daily.room.message
// answers the Assistant while assistant-actions is on, and nobody else: not
// the member's own channel, not a connector, and not the Assistant with the
// option off.
func TestDailyRoomMessageAnswersOnlyTheAssistantWithActions(t *testing.T) {
	t.Parallel()
	read := func(l *Local, id string) (protocol.DailyRoomMessageResult, *protocol.Error) {
		raw, _ := json.Marshal(protocol.DailyRoomMessageParams{MessageID: id})
		out, perr := l.Call(t.Context(), protocol.MethodDailyRoomMessage, raw)
		var got protocol.DailyRoomMessageResult
		if perr == nil {
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatal(err)
			}
		}
		return got, perr
	}
	env := func(actions bool) (*testEnv, string) {
		e := newDailyEnv(t, actions)
		msg := handlerRoomMessage("", e.ws.ID, e.run.ID, e.member.ID)
		if err := e.store.CreateRoomMessage(t.Context(), msg); err != nil {
			t.Fatal(err)
		}
		return e, msg.ID
	}
	on, id := env(true)
	off, offID := env(false)
	if _, perr := read(off.srv.AssistantLocal(off.member.ID), offID); perr == nil || perr.Code != protocol.CodeMethodNotFound {
		t.Errorf("the Assistant with the option off reading a room message = %v; want method not found", perr)
	}
	if _, perr := read(on.srv.Local(on.member.ID), id); perr == nil || perr.Code != protocol.CodeMethodNotFound {
		t.Errorf("the member's channel reading a room message = %v; want method not found", perr)
	}
	connector := on.srv.ConnectorLocal(ConnectorGrant{Member: on.member.ID}, "con-a", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	if got, perr := read(connector, id); perr == nil {
		t.Errorf("a connector reading a room message = %+v; want it refused", got)
	}
	got, perr := read(on.srv.AssistantLocal(on.member.ID), id)
	if perr != nil || got.Message.ID != id || got.Message.Body != "please continue" || got.Message.RunID != string(on.run.ID) {
		t.Fatalf("the Assistant reading a room message = %+v, %v", got, perr)
	}
}
