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
		"denied":    {State: protocol.RoomMessageDenied},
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
	if m["state"] != "not_sent" || out["untrusted"].(map[string]any)["failure"].(map[string]any)["message"] != injection ||
		strings.Contains(text, injection) || strings.Contains(trusted(t, out), injection) {
		t.Fatalf("a refused message = %q %v", text, out)
	}
	if text, _, m := status("denied"); m["state"] != "denied" || m["write"] != writeFailed || !strings.Contains(text, "declined it") || !strings.Contains(text, "Ask the user") {
		t.Fatalf("a denied message = %q %v", text, m)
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
	if text, _, m := status("never-used"); m["state"] != noMessage || !strings.Contains(text, "No message of yours") || !strings.Contains(text, "is safe") {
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
