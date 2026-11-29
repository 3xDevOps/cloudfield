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
		"uncertain": {State: protocol.RoomMessageUncertain, Body: "use a token bucket"},
	}
	f.answers[protocol.MethodRunRoomList] = func(raw json.RawMessage) (any, error) {
		var p protocol.RunRoomListParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		m, ok := kept[p.IdempotencyKey]
		if !ok || p.RunID != "run-1" || p.WorkspaceID != "ws-1" {
			return protocol.RoomMessageListResult{Messages: []protocol.RoomMessage{}}, nil
		}
		m.ActorID, m.IdempotencyKey, m.CreatedAt = "mem-me", p.IdempotencyKey, "2026-11-29T10:00:00Z"
		return protocol.RoomMessageListResult{Messages: []protocol.RoomMessage{m}}, nil
	}
	storedLog(f, nil)
	status := func(key string) (string, map[string]any, map[string]any) {
		t.Helper()
		f.calls = nil
		text, out := run(t, cs, "aether_get_session", map[string]any{"run_id": "run-1", "idempotency_key": key})
		for _, call := range f.calls {
			switch call.method {
			case protocol.MethodRunGet, protocol.MethodServerInfo, protocol.MethodRunRoomList, protocol.MethodRunACPHistory:
			default:
				t.Fatalf("a status read called %s", call.method)
			}
		}
		if out["run"] != nil || out["idempotency_key"] != key {
			t.Fatalf("a status read answered %v, want only the message", out)
		}
		return text, out, out["message"].(map[string]any)
	}

	if text, _, m := status("sent"); m["state"] != "sent" || m["write"] != writeDone || text != "Your message to session run-1 with idempotency_key sent is sent." {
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
	if text, _, m := status("never-used"); m["state"] != noMessage || !strings.Contains(text, "No message of yours") || !strings.Contains(text, "is safe") {
		t.Fatalf("a key with no message = %q %v", text, m)
	}

	// Uncertain: the stored conversation settles it when it holds the
	// prompt; when it does not, the answer says it cannot tell.
	if text, _, m := status("uncertain"); m["state"] != "uncertain" || m["write"] != writeUnknown || m["in_conversation_seq"] != nil || !strings.Contains(text, "is not known") {
		t.Fatalf("an uncertain message with no trace = %q %v", text, m)
	}
	prompt := textItem("message", "user", "u1", "", "From Ada: use a token bucket", true)
	prompt["time"] = "2026-11-29T10:00:02.5Z"
	earlier := textItem("message", "user", "u0", "", "use a token bucket", true)
	earlier["time"] = "2026-11-29T09:00:00Z"
	storedLog(f, stored(one(earlier), one(prompt), said("m1", "Done.")))
	if text, _, m := status("uncertain"); m["in_conversation_seq"] != float64(2) || m["write"] != writeUnknown || !strings.Contains(text, "it was delivered") {
		t.Fatalf("an uncertain message whose prompt is stored = %q %v", text, m)
	}
	storedLog(f, one(earlier))
	if text, _, m := status("uncertain"); m["in_conversation_seq"] != nil || !strings.Contains(text, "is not known") {
		t.Fatalf("an uncertain message, with the same words prompted before it was sent = %q %v", text, m)
	}
	terminal := testRun
	terminal.ACP, terminal.Mode = false, "tui"
	f.answers[protocol.MethodRunGet] = returns(protocol.RunResult{Run: terminal})
	if text, _, _ := status("uncertain"); !strings.Contains(text, "runs in a terminal") || !strings.Contains(text, "is not known") {
		t.Fatalf("an uncertain message to a terminal session = %q", text)
	}

	// A server from before the lookup answers with the room's page.
	f.answers[protocol.MethodRunRoomList] = returns(protocol.RoomMessageListResult{Messages: []protocol.RoomMessage{{ActorID: "mem-ada", IdempotencyKey: "other", State: protocol.RoomMessageSent}}})
	if text, _, failed := try(t, cs, "aether_get_session", map[string]any{"run_id": "run-1", "idempotency_key": "sent"}); !failed || strings.Contains(text, "is sent") {
		t.Fatalf("a server that ignores the key = %q, want a refusal, never another member's message", text)
	}
}

// A message the server could not confirm is not a write that is done.
func TestUncertainMessageIsNotDone(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodRunInject] = returns(protocol.RunRoomPostResult{Message: protocol.RoomMessage{State: protocol.RoomMessageUncertain}})
	cs := connectorSession(t, f, ScopeWrite)
	text, out := run(t, cs, "aether_message_session", map[string]any{"run_id": "run-1", "message": "hi", "idempotency_key": "k-1"})
	if out["state"] != "uncertain" || out["write"] != writeUnknown || !strings.Contains(text, "aether_get_session with run_id and idempotency_key k-1") {
		t.Fatalf("an uncertain message = %q %v, want write unknown and the read that says what is known", text, out)
	}
}
