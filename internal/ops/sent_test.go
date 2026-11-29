package ops

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A call that timed out leaves its caller not knowing whether the message
// landed. aether_get_session with the message's idempotency_key answers
// what became of it, and nothing else of the session.
func TestGetSessionAnswersWhatBecameOfAMessage(t *testing.T) {
	f := newFake(t)
	cs := connectorSession(t, f)
	f.answers[protocol.MethodServerInfo] = returns(protocol.ServerInfoResult{DashboardURL: "https://aether.example", Member: protocol.Member{ID: "mem-me"}})
	due := "2026-11-29T10:00:45Z"
	kept := map[string]protocol.RoomMessage{
		"sent":      {State: protocol.RoomMessageSent},
		"queued":    {State: protocol.RoomMessageQueued, DeliverAfter: &due},
		"refused":   {State: protocol.RoomMessageNotSent, Failure: &protocol.RoomMessageFailure{Code: "session_protected", Message: injection}},
		"uncertain": {State: protocol.RoomMessageUncertain},
		"denied":    {State: protocol.RoomMessageDenied, DeliverAfter: &due},
		"cancelled": {State: protocol.RoomMessageCancelled},
		"dropped":   {State: protocol.RoomMessageNotSent, DeliveredAt: &due, AgentDelivery: "queued", Failure: &protocol.RoomMessageFailure{Code: "agent_disconnected", Message: injection}},
		"taken":     {State: protocol.RoomMessageUncertain, AgentDelivery: "delivered"},
		"a-reply":   {State: protocol.RoomMessageSent, Kind: protocol.RoomMessageReply},
		"a-notice":  {State: protocol.RoomMessageSent, Via: "agent mail"},
		"held":      {State: protocol.RoomMessageSent, AgentDelivery: "queued"},
	}
	f.answers[protocol.MethodRunRoomList] = func(raw json.RawMessage) (any, error) {
		var p protocol.RunRoomListParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		m, ok := kept[p.IdempotencyKey]
		if !ok || p.RunID != "run-1" || p.WorkspaceID != "ws-1" {
			return protocol.RoomMessageListResult{Messages: []protocol.RoomMessage{}, ByKey: true}, nil
		}
		m.ActorID, m.IdempotencyKey, m.CreatedAt = "mem-me", p.IdempotencyKey, "2026-11-29T10:00:00Z"
		if m.Kind == "" {
			m.Kind = protocol.RoomMessageSteerRequest
		}
		return protocol.RoomMessageListResult{Messages: []protocol.RoomMessage{m}, ByKey: true}, nil
	}
	status := func(key string) (string, map[string]any, map[string]any) {
		t.Helper()
		f.calls = nil
		text, out := run(t, cs, "aether_get_session", map[string]any{"run_id": "run-1", "idempotency_key": key})
		for _, call := range f.calls {
			switch call.method {
			case protocol.MethodRunGet, protocol.MethodServerInfo, protocol.MethodRunRoomList:
			default:
				t.Fatalf("a status read called %s", call.method)
			}
		}
		if out["run"] != nil || out["idempotency_key"] != key {
			t.Fatalf("a status read answered %v, want only the message", out)
		}
		return text, out, out["message"].(map[string]any)
	}

	if text, _, m := status("sent"); m["state"] != "sent" || m["write"] != writeDone || text != "Your message to session run-1 with that idempotency_key is sent." {
		t.Fatalf("a sent message = %q %v", text, m)
	}
	if text, _, m := status("queued"); m["state"] != "queued" || m["write"] != writePending || m["deliver_after"] != due || !strings.Contains(text, "not yet delivered") {
		t.Fatalf("a queued message = %q %v", text, m)
	}
	text, out, m := status("refused")
	if m["state"] != "not_sent" || m["write"] != writeFailed || out["untrusted"].(map[string]any)["failure"].(map[string]any)["message"] != injection ||
		strings.Contains(text, injection) || strings.Contains(trusted(t, out), injection) || !strings.Contains(text, "did not deliver it") {
		t.Fatalf("a refused message = %q %v", text, out)
	}
	// A reason recorded after the message was handed over does not prove the
	// agent never had it, and the row keeps the fields of the handover.
	text, out, m = status("dropped")
	if m["state"] != "not_sent" || m["write"] != writeUnknown || m["delivered_at"] != nil || m["agent_delivery"] != nil ||
		!strings.Contains(text, "does not prove the agent never received it") || !strings.Contains(text, "could deliver it twice") || strings.Contains(text, injection) {
		t.Fatalf("a message stored not sent after its handover = %q %v", text, out)
	}
	if text, _, m := status("denied"); m["state"] != "denied" || m["write"] != writeFailed || m["deliver_after"] != nil || !strings.Contains(text, "declined it") || !strings.Contains(text, "Ask the user") {
		t.Fatalf("a denied message = %q %v", text, m)
	}
	if text, _, m := status("cancelled"); m["state"] != "cancelled" || m["write"] != writeFailed || !strings.Contains(text, "cancelled before it was delivered") {
		t.Fatalf("a cancelled message = %q %v", text, m)
	}
	if text, _, m := status("taken"); m["state"] != "uncertain" || m["write"] != writeUnknown || m["agent_delivery"] != "delivered" || !strings.Contains(text, "do not send it again") {
		t.Fatalf("an uncertain message the agent is recorded to have taken = %q %v", text, m)
	}
	if text, _, m := status("held"); m["state"] != "sent" || m["agent_delivery"] != "queued" || !strings.Contains(text, "has not recorded the agent taking it") {
		t.Fatalf("a message the agent holds behind its turn = %q %v", text, m)
	}
	if text, _, m := status("a-reply"); m["state"] != keyTaken || m["kind"] != "reply" || !strings.Contains(text, "A message needs another key") {
		t.Fatalf("a key used for a reply = %q %v", text, m)
	}
	if text, _, m := status("a-notice"); m["state"] != keyTaken || m["kind"] != "notice" || !strings.Contains(text, "a notice the server wrote") {
		t.Fatalf("the key of a server notice = %q %v", text, m)
	}
	if text, _, m := status("never-used"); m["state"] != noMessage || !strings.Contains(text, "under your member ID mem-me") || !strings.Contains(text, "do not send it again on the strength of this") {
		t.Fatalf("a key with no message = %q %v", text, m)
	}

	// Uncertain cannot be settled from what the server stores: the answer
	// says so and names the read that shows whether the agent acted.
	if text, _, m := status("uncertain"); m["state"] != "uncertain" || m["write"] != writeUnknown || !strings.Contains(text, "cannot say whether it was delivered") ||
		!strings.Contains(text, "could deliver it twice") {
		t.Fatalf("an uncertain message = %q %v", text, m)
	}

	// A server from before the lookup answers with the room's page, which
	// can be empty: neither is taken for an answer about the key.
	for _, page := range [][]protocol.RoomMessage{{{ActorID: "mem-ada", IdempotencyKey: "other", State: protocol.RoomMessageSent}}, {}} {
		f.answers[protocol.MethodRunRoomList] = returns(protocol.RoomMessageListResult{Messages: page})
		if text, _, failed := try(t, cs, "aether_get_session", map[string]any{"run_id": "run-1", "idempotency_key": "sent"}); !failed || !strings.Contains(text, "cannot look a message up") {
			t.Fatalf("a server that ignores the key, answering %d messages = %q, want a refusal", len(page), text)
		}
	}
}

// A message the server could not confirm is not a write that is done.
func TestUncertainMessageIsNotDone(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodRunInject] = returns(protocol.RunRoomPostResult{Message: protocol.RoomMessage{State: protocol.RoomMessageUncertain}})
	cs := connectorSession(t, f, ScopeWrite)
	text, out := run(t, cs, "aether_message_session", map[string]any{"run_id": "run-1", "message": "hi", "idempotency_key": "k-1"})
	if out["state"] != "uncertain" || out["write"] != writeUnknown || !strings.Contains(text, "aether_get_session with run_id and this result's idempotency_key") {
		t.Fatalf("an uncertain message = %q %v, want write unknown and the read that says what is known", text, out)
	}
}

// A message stored as not sent for a reason recorded after its handover may
// have reached the agent. The send does not say to send it again, names the
// key of a keyless one, and a keyless repeat is not a new message.
func TestNotSentMessageTheAgentMayHaveIsNotOfferedAgain(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodServerInfo] = returns(protocol.ServerInfoResult{DashboardURL: "https://aether.example", Member: protocol.Member{ID: "mem-may"}})
	f.answers[protocol.MethodRunInject] = returns(protocol.RunRoomPostResult{Message: protocol.RoomMessage{State: protocol.RoomMessageNotSent, Kind: protocol.RoomMessageSteerRequest,
		Failure: &protocol.RoomMessageFailure{Code: "agent_refused", Message: "cancelled"}}})
	cs := connectorSession(t, f, ScopeWrite)
	text, _, failed := try(t, cs, "aether_message_session", map[string]any{"run_id": "run-1", "message": "hi", "idempotency_key": "k-1"})
	if !failed || !strings.HasPrefix(text, "whether the message reached session run-1 is unknown") || !strings.Contains(text, "does not prove the agent never received it") ||
		!strings.Contains(text, "only on their word") || strings.Contains(text, "returns this refusal") || strings.Contains(text, "was not sent") {
		t.Fatalf("a keyed message the agent may have = %q (failed %v), want no offer to send it again", text, failed)
	}
	f.calls = nil
	text, _, failed = try(t, cs, "aether_message_session", map[string]any{"run_id": "run-1", "message": "may have it"})
	var first protocol.RunInjectParams
	if err := json.Unmarshal([]byte(f.acted().params), &first); err != nil {
		t.Fatal(err)
	}
	if !failed || !strings.Contains(text, "it is stored under idempotency_key "+first.IdempotencyKey) {
		t.Fatalf("a keyless message the agent may have = %q, want the key %q the tool sent it under", text, first.IdempotencyKey)
	}
	f.calls = nil
	try(t, cs, "aether_message_session", map[string]any{"run_id": "run-1", "message": "may have it"})
	var second protocol.RunInjectParams
	if err := json.Unmarshal([]byte(f.acted().params), &second); err != nil {
		t.Fatal(err)
	}
	if second.IdempotencyKey != first.IdempotencyKey {
		t.Fatalf("a keyless repeat went out under %q, want the first key %q so that the server delivers nothing new", second.IdempotencyKey, first.IdempotencyKey)
	}
}

// The server answers a repeated key with the row stored under it, whatever
// its kind. A key the caller used for a reply is not a message that was sent.
func TestMessageUnderAKeyOfAnotherKindIsNotSent(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodRunInject] = returns(protocol.RunRoomPostResult{Message: protocol.RoomMessage{State: protocol.RoomMessageSent, Kind: protocol.RoomMessageReply}})
	cs := connectorSession(t, f, ScopeWrite)
	text, _, failed := try(t, cs, "aether_message_session", map[string]any{"run_id": "run-1", "message": "hi", "idempotency_key": "k-reply"})
	if !failed || !strings.Contains(text, "idempotency_key k-reply belongs to a reply in session run-1, so nothing was sent to its agent") {
		t.Fatalf("a message under a reply's key = %q (failed %v), want a refusal", text, failed)
	}
}

// The send and the read by key say the same write for the same stored row.
func TestMessageWriteMatchesTheReadByKey(t *testing.T) {
	for state, want := range map[protocol.RoomMessageState]string{
		protocol.RoomMessageDenied: writeFailed, protocol.RoomMessageCancelled: writeFailed,
		protocol.RoomMessageQueued: writePending, protocol.RoomMessageSent: writeDone, protocol.RoomMessageUncertain: writeUnknown,
	} {
		f := newFake(t)
		f.answers[protocol.MethodRunInject] = returns(protocol.RunRoomPostResult{Message: protocol.RoomMessage{State: state, Kind: protocol.RoomMessageSteerRequest}})
		cs := connectorSession(t, f, ScopeWrite)
		_, out := run(t, cs, "aether_message_session", map[string]any{"run_id": "run-1", "message": "hi", "idempotency_key": "k-" + string(state)})
		if out["write"] != want || want != writeOf(protocol.RoomMessage{State: state}) {
			t.Fatalf("a replayed %s message has write %v, want %s as the read by key says", state, out["write"], want)
		}
	}
}

// A session with no agent to take a message, such as one switching modes,
// refuses it before any write. The same keyless text sent again is then a
// new message, not the stored refusal.
func TestKeylessMessageAnUnavailableSessionRefusedIsSentAgain(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodServerInfo] = returns(protocol.ServerInfoResult{DashboardURL: "https://aether.example", Member: protocol.Member{ID: "mem-switch"}})
	f.answers[protocol.MethodRunInject] = returns(protocol.RunRoomPostResult{Message: protocol.RoomMessage{State: protocol.RoomMessageNotSent, Kind: protocol.RoomMessageSteerRequest,
		Failure: &protocol.RoomMessageFailure{Code: "session_unavailable", Message: "the session is switching"}}})
	cs := connectorSession(t, f, ScopeWrite)
	text, _, failed := try(t, cs, "aether_message_session", map[string]any{"run_id": "run-1", "message": "after the switch"})
	refused := f.acted().params
	if !failed || !strings.Contains(text, "was not sent (session_unavailable") || !strings.Contains(text, "send it again") {
		t.Fatalf("a keyless message to a switching session = %q (failed %v)", text, failed)
	}
	f.calls = nil
	f.answers[protocol.MethodRunInject] = returns(protocol.RunRoomPostResult{Message: protocol.RoomMessage{State: protocol.RoomMessageSent, Kind: protocol.RoomMessageSteerRequest}})
	if text, _, failed := try(t, cs, "aether_message_session", map[string]any{"run_id": "run-1", "message": "after the switch"}); failed || f.acted().params == refused {
		t.Fatalf("the same text after the switch = %q (failed %v) under the refused key, want a new send", text, failed)
	}
}

// A message handed over while the agent's turn runs is sent, and the send
// says, as the read does, that the agent is not recorded to have taken it.
func TestMessageQueuedForTheAgentSaysSo(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodRunInject] = returns(protocol.RunRoomPostResult{Message: protocol.RoomMessage{State: protocol.RoomMessageSent, Kind: protocol.RoomMessageSteerRequest, AgentDelivery: "queued"}})
	cs := connectorSession(t, f, ScopeWrite)
	text, out := run(t, cs, "aether_message_session", map[string]any{"run_id": "run-1", "message": "hi", "idempotency_key": "k-held"})
	if out["state"] != "sent" || out["agent_delivery"] != "queued" || !strings.Contains(text, "has not recorded taking it") {
		t.Fatalf("a message the agent holds behind its turn = %q %v", text, out)
	}
}
