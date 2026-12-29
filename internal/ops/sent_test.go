package ops

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// A call that timed out leaves its caller not knowing whether the message
// landed. cloudfield_get_session with the message's idempotency_key answers
// what became of it, and nothing else of the session.
func TestGetSessionAnswersWhatBecameOfAMessage(t *testing.T) {
	f := newFake(t)
	cs := connectorSession(t, f)
	f.answers[protocol.MethodServerInfo] = returns(protocol.ServerInfoResult{DashboardURL: "https://cloudfield.example", Member: protocol.Member{ID: "mem-me"}})
	due := "2026-11-29T10:00:45Z"
	kept := map[string]protocol.RoomMessage{
		"sent":         {State: protocol.RoomMessageSent},
		"by-assistant": {State: protocol.RoomMessageSent, Via: "the Assistant"},
		"by-connector": {State: protocol.RoomMessageSent, Via: "the \u0410ssistant"},
		"queued":       {State: protocol.RoomMessageQueued, DeliverAfter: &due},
		"refused":      {State: protocol.RoomMessageNotSent, Failure: &protocol.RoomMessageFailure{Code: "session_protected", Message: injection}},
		"uncertain":    {State: protocol.RoomMessageUncertain},
		"denied":       {State: protocol.RoomMessageDenied, DeliverAfter: &due},
		"cancelled":    {State: protocol.RoomMessageCancelled},
		"dropped":      {State: protocol.RoomMessageNotSent, DeliveredAt: &due, AgentDelivery: "queued", Failure: &protocol.RoomMessageFailure{Code: "agent_disconnected", Message: injection}},
		"taken":        {State: protocol.RoomMessageUncertain, AgentDelivery: "delivered"},
		"a-reply":      {State: protocol.RoomMessageSent, Kind: protocol.RoomMessageReply},
		"a-comment":    {State: protocol.RoomMessageSent, Kind: protocol.RoomMessageComment, Via: "the Assistant"},
		"a-notice":     {State: protocol.RoomMessageSent, Via: "agent mail"},
		"held":         {State: protocol.RoomMessageSent, AgentDelivery: "queued"},
		"unopened":     {State: protocol.RoomMessageSent, AgentDelivery: "queued", AwaitsConversation: true},
		"no-sandbox":   {State: protocol.RoomMessageSent, AgentDelivery: "queued", Cause: protocol.RoomCauseSandbox},
		"rode-boot":    {State: protocol.RoomMessageSent, AgentDelivery: "delivered", Cause: protocol.RoomCauseSandbox},
		"steerable":    {State: protocol.RoomMessageSent, AgentDelivery: "queued", BehindTurnSteerable: true},
		"behind":       {State: protocol.RoomMessageSent, AgentDelivery: "queued", BehindTurnSince: "2026-11-29T09:30:00Z", BehindTurnSteerable: true},
		"stuck":        {State: protocol.RoomMessageSent, AgentDelivery: "queued", BehindTurnSince: "2026-11-29T09:30:00Z"},
		"steer-failed": {State: protocol.RoomMessageUncertain, Failure: &protocol.RoomMessageFailure{Code: "write_uncertain", Message: "deliver now: " + injection}},
		"agent-gone":   {State: protocol.RoomMessageUncertain, Failure: &protocol.RoomMessageFailure{Code: "agent_disconnected", Message: injection}},
		"unaccepted":   {State: protocol.RoomMessageUncertain, AgentDelivery: "taken", Failure: &protocol.RoomMessageFailure{Code: "agent_disconnected", Message: injection}},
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
		text, out := run(t, cs, "cloudfield_get_session", map[string]any{"run_id": "run-1", "idempotency_key": key})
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
	if _, _, m := status("by-assistant"); m["state"] != "sent" || m["from_assistant"] != true || m["connector"] != nil {
		t.Fatalf("a message the assistant sent = %v, want from_assistant", m)
	}
	if _, _, m := status("by-connector"); m["from_assistant"] != nil || m["connector"] != "the \u0410ssistant" {
		t.Fatalf("a message a connector named like the Assistant sent = %v, want its connector and no from_assistant", m)
	}
	if _, _, m := status("a-comment"); m["state"] != keyTaken || m["from_assistant"] != true {
		t.Fatalf("a comment the assistant posted under the key = %v, want from_assistant", m)
	}
	if _, _, m := status("sent"); m["from_assistant"] != nil || m["connector"] != nil {
		t.Fatalf("a message sent in person = %v, want no sender mark", m)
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
	if text, _, m := status("held"); m["state"] != "sent" || m["agent_delivery"] != "queued" || m["behind_turn_since"] != nil || !strings.Contains(text, "has not recorded the agent taking it") || strings.Contains(text, "steer: true") {
		t.Fatalf("a message the agent holds behind its turn = %q %v", text, m)
	}
	if text, _, m := status("unopened"); m["awaits_conversation"] != true || !strings.Contains(text, "no conversation open") || !strings.Contains(text, "a person chooses Retry or Start a new conversation") {
		t.Fatalf("a message that waits for a conversation = %q %v", text, m)
	}
	if text, _, m := status("no-sandbox"); m["cause"] != protocol.RoomCauseSandbox || !strings.Contains(text, "It is held: the session's sandbox is not up") || !strings.Contains(text, "Do not send it again") {
		t.Fatalf("a message that waits for a sandbox = %q %v", text, m)
	}
	if text, _, m := status("rode-boot"); m["cause"] != nil || m["agent_delivery"] != "delivered" || strings.Contains(text, "held") {
		t.Fatalf("a message the agent took after it waited for a sandbox = %q %v", text, m)
	}
	if text, _, m := status("steerable"); m["behind_turn_since"] != nil || strings.Contains(text, "running since") || !strings.Contains(text, "While you are in control of the session, repeating your cloudfield_message_session call with this idempotency_key and steer: true") {
		t.Fatalf("a message queued behind the turn of an agent that steers = %q %v", text, m)
	}
	if text, _, m := status("behind"); m["behind_turn_since"] != "2026-11-29T09:30:00Z" ||
		!strings.Contains(text, "queued behind a turn running since 2026-11-29T09:30:00Z") || !strings.Contains(text, "While you are in control of the session, repeating your cloudfield_message_session call with this idempotency_key and steer: true") {
		t.Fatalf("a message long queued behind a running turn = %q %v", text, m)
	}
	if text, _, m := status("stuck"); m["behind_turn_since"] != "2026-11-29T09:30:00Z" || strings.Contains(text, "steer: true") || !strings.Contains(text, "It is delivered when the turn ends.") {
		t.Fatalf("a message long queued behind the turn of an agent without steering = %q %v", text, m)
	}
	if text, out, m := status("steer-failed"); m["state"] != "uncertain" || out["untrusted"].(map[string]any)["failure"].(map[string]any)["message"] != "deliver now: "+injection ||
		strings.Contains(text, injection) || !strings.Contains(text, "Its steer into the running turn failed") {
		t.Fatalf("a message whose deliver now steer failed = %q %v", text, out)
	}
	if text, out, m := status("agent-gone"); m["state"] != "uncertain" || m["write"] != "unknown" || out["untrusted"].(map[string]any)["failure"].(map[string]any)["code"] != "agent_disconnected" ||
		strings.Contains(text, injection) || !strings.Contains(text, "disconnected before the server confirmed it took the message") {
		t.Fatalf("a message whose agent disconnected unconfirmed = %q %v", text, out)
	}
	// One handed to the agent, which never accepted it, reads as any
	// uncertain message: it may be sent again on the user's word.
	if text, _, m := status("unaccepted"); m["state"] != "uncertain" || m["write"] != writeUnknown ||
		!strings.Contains(text, "could not confirm that the agent received it") || strings.Contains(text, "do not send it again") {
		t.Fatalf("a message the agent never accepted = %q %v", text, m)
	}
	if text, _, m := status("a-reply"); m["state"] != keyTaken || m["kind"] != "reply" || !strings.Contains(text, "A message needs another key") {
		t.Fatalf("a key used for a reply = %q %v", text, m)
	}
	if text, _, m := status("a-notice"); m["state"] != keyTaken || m["kind"] != "notice" || !strings.Contains(text, "a notice the server wrote") {
		t.Fatalf("the key of a server notice = %q %v", text, m)
	}
	if text, _, m := status("never-used"); m["state"] != noMessage || !strings.Contains(text, "under your member ID mem-me") || !strings.Contains(text, "That is not proof it was not sent") || !strings.Contains(text, "do not send it again under a new key on the strength of this") {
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
		if text, _, failed := try(t, cs, "cloudfield_get_session", map[string]any{"run_id": "run-1", "idempotency_key": "sent"}); !failed || !strings.Contains(text, "cannot look a message up") {
			t.Fatalf("a server that ignores the key, answering %d messages = %q, want a refusal", len(page), text)
		}
	}
}

// A message the server could not confirm is not a write that is done.
func TestUncertainMessageIsNotDone(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodRunInject] = returns(protocol.RunRoomPostResult{Message: protocol.RoomMessage{State: protocol.RoomMessageUncertain}})
	cs := connectorSession(t, f, ScopeWrite)
	text, out := run(t, cs, "cloudfield_message_session", map[string]any{"run_id": "run-1", "message": "hi", "idempotency_key": "k-1"})
	if out["state"] != "uncertain" || out["write"] != writeUnknown || !strings.Contains(text, "cloudfield_get_session with run_id and this result's idempotency_key") {
		t.Fatalf("an uncertain message = %q %v, want write unknown and the read that says what is known", text, out)
	}
}

// A message stored as not sent for a reason recorded after its handover may
// have reached the agent. The send does not say to send it again and names
// the key of a keyless one.
func TestNotSentMessageTheAgentMayHaveIsNotOfferedAgain(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodServerInfo] = returns(protocol.ServerInfoResult{DashboardURL: "https://cloudfield.example", Member: protocol.Member{ID: "mem-may"}})
	f.answers[protocol.MethodRunInject] = returns(protocol.RunRoomPostResult{Message: protocol.RoomMessage{State: protocol.RoomMessageNotSent, Kind: protocol.RoomMessageSteerRequest,
		Failure: &protocol.RoomMessageFailure{Code: "agent_refused", Message: "cancelled"}}})
	cs := connectorSession(t, f, ScopeWrite)
	text, _, failed := try(t, cs, "cloudfield_message_session", map[string]any{"run_id": "run-1", "message": "hi", "idempotency_key": "k-1"})
	if !failed || !strings.HasPrefix(text, "whether the message reached session run-1 is unknown") || !strings.Contains(text, "does not prove the agent never received it") ||
		!strings.Contains(text, "only on their word") || strings.Contains(text, "returns this refusal") || strings.Contains(text, "was not sent") {
		t.Fatalf("a keyed message the agent may have = %q (failed %v), want no offer to send it again", text, failed)
	}
	f.calls = nil
	text, _, failed = try(t, cs, "cloudfield_message_session", map[string]any{"run_id": "run-1", "message": "may have it"})
	var first protocol.RunInjectParams
	if err := json.Unmarshal([]byte(f.acted().params), &first); err != nil {
		t.Fatal(err)
	}
	if !failed || !strings.Contains(text, "this refusal is stored under idempotency_key "+first.IdempotencyKey) {
		t.Fatalf("a keyless message the agent may have = %q, want the key %q the tool sent it under", text, first.IdempotencyKey)
	}
}

// The server answers a repeated key with the row stored under it, whatever
// its kind. A key the caller used for a reply is not a message that was sent.
func TestMessageUnderAKeyOfAnotherKindIsNotSent(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodRunInject] = returns(protocol.RunRoomPostResult{Message: protocol.RoomMessage{State: protocol.RoomMessageSent, Kind: protocol.RoomMessageReply}})
	cs := connectorSession(t, f, ScopeWrite)
	text, _, failed := try(t, cs, "cloudfield_message_session", map[string]any{"run_id": "run-1", "message": "hi", "idempotency_key": "k-reply"})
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
		_, out := run(t, cs, "cloudfield_message_session", map[string]any{"run_id": "run-1", "message": "hi", "idempotency_key": "k-" + string(state)})
		if out["write"] != want || want != writeOf(protocol.RoomMessage{State: state}) {
			t.Fatalf("a replayed %s message has write %v, want %s as the read by key says", state, out["write"], want)
		}
	}
}

// A message handed over while the agent's turn runs is sent, and the send
// says, as the read does, that the agent is not recorded to have taken it.
func TestMessageQueuedForTheAgentSaysSo(t *testing.T) {
	f := newFake(t)
	cs := connectorSession(t, f, ScopeWrite)
	queued := protocol.RoomMessage{State: protocol.RoomMessageSent, Kind: protocol.RoomMessageSteerRequest, AgentDelivery: "queued"}
	send := func(res protocol.RunRoomPostResult, steer bool) (string, map[string]any) {
		t.Helper()
		f.answers[protocol.MethodRunInject] = returns(res)
		return run(t, cs, "cloudfield_message_session", map[string]any{"run_id": "run-1", "message": "hi", "idempotency_key": "k-held", "steer": steer})
	}
	steerable := queued
	steerable.BehindTurnSteerable = true
	if text, out := send(protocol.RunRoomPostResult{Message: steerable}, false); out["state"] != "sent" || out["agent_delivery"] != "queued" || !strings.Contains(text, "has not recorded taking it") || !strings.Contains(text, "idempotency_key and steer: true delivers it into that turn now") {
		t.Fatalf("a message the agent holds behind its turn = %q %v", text, out)
	}
	if text, _ := send(protocol.RunRoomPostResult{Message: queued}, false); strings.Contains(text, "steer: true") || !strings.Contains(text, "It is delivered when the running turn ends, or, while the agent is not running, once it starts again.") {
		t.Fatalf("a message held behind the turn of an agent without steering = %q", text)
	}
	// No turn runs in a session with no conversation open: the message
	// waits for a person's choice, with or without steer.
	held := queued
	held.AwaitsConversation = true
	for _, steer := range []bool{false, true} {
		text, out := send(protocol.RunRoomPostResult{Message: held, Outcome: "queued"}, steer)
		if out["awaits_conversation"] != true || strings.Contains(text, "turn") || !strings.Contains(text, "no conversation open") ||
			!strings.Contains(text, "a person chooses Retry or Start a new conversation") || !strings.Contains(text, "Do not send it again") {
			t.Fatalf("a message held for a conversation, steer %v = %q %v", steer, text, out)
		}
	}
	// A message that waits for a sandbox or for a terminal's agent says
	// which, and what brings it, with or without steer.
	for cause, says := range map[string][]string{
		protocol.RoomCauseSandbox:         {"the session's sandbox is not up", "cloudfield_get_session says whether one is starting", "cloudfield_resume_session starts one when none is"},
		protocol.RoomCauseAgentNotRunning: {"the session's agent is not running in its terminal", "cloudfield_resume_session starts it again on its recorded conversation"},
	} {
		waits := queued
		waits.Cause = cause
		for _, steer := range []bool{false, true} {
			text, out := send(protocol.RunRoomPostResult{Message: waits, Outcome: "queued"}, steer)
			if out["cause"] != cause || strings.Contains(text, "turn") || !strings.Contains(text, "Do not send it again") {
				t.Fatalf("a message held for cause %s, steer %v = %q %v", cause, steer, text, out)
			}
			for _, want := range says {
				if !strings.Contains(text, want) {
					t.Fatalf("a message held for cause %s, steer %v = %q, want it to say %q", cause, steer, text, want)
				}
			}
		}
	}
	// A repeat with steer that sent nothing answers with the queued row and
	// the server's reason, and does not invite sending it again.
	reason := "scheduler: the prompt was not sent: acphost: the agent does not support adding a message to its running turn"
	if text, out := send(protocol.RunRoomPostResult{Message: queued, NotDelivered: reason}, true); out["not_delivered"] != reason || !strings.Contains(text, "still queued") || !strings.Contains(text, reason) || !strings.Contains(text, "do not send it again") {
		t.Fatalf("a repeat with steer refused before sending = %q %v", text, out)
	}
	// The turn ended as it was steered, so it started a turn of its own.
	if text, _ := send(protocol.RunRoomPostResult{Message: queued, Outcome: "sent"}, true); strings.Contains(text, "waits for") || !strings.Contains(text, "started a turn of its own") {
		t.Fatalf("a repeat with steer that started a turn = %q", text)
	}
	// The turn ended as it was steered and another turn runs: it went back
	// to the front of the queue.
	if text, _ := send(protocol.RunRoomPostResult{Message: queued, Outcome: "queued"}, true); !strings.Contains(text, "was not added to a running turn and waits for the agent to take it") || strings.Contains(text, "cloudfield_get_session") {
		t.Fatalf("a repeat with steer put back in the queue = %q", text)
	}
	// Still queued with no outcome: the agent already took it, or a server
	// from before delivering a queued message now.
	if text, _ := send(protocol.RunRoomPostResult{Message: queued}, true); !strings.Contains(text, "did not deliver it into a running turn") || strings.Contains(text, "steer: true") {
		t.Fatalf("a repeat with steer of a message still queued = %q", text)
	}
}

// A repeat of a message still waiting for approval, or denied, is not told
// to send the text again under a new key: both could then be delivered.
func TestRepeatOfAQueuedMessageIsNotOfferedANewKey(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodServerInfo] = returns(protocol.ServerInfoResult{DashboardURL: "https://cloudfield.example", Member: protocol.Member{ID: "mem-queued"}})
	due := "2026-11-29T10:00:45Z"
	f.answers[protocol.MethodRunInject] = returns(protocol.RunRoomPostResult{Message: protocol.RoomMessage{State: protocol.RoomMessageQueued, Kind: protocol.RoomMessageSteerRequest, DeliverAfter: &due}})
	cs := connectorSession(t, f, ScopeWrite)
	run(t, cs, "cloudfield_message_session", map[string]any{"run_id": "run-1", "message": "please rebase"})
	text, out := run(t, cs, "cloudfield_message_session", map[string]any{"run_id": "run-1", "message": "please rebase"})
	if out["duplicate"] != true || out["write"] != writePending || strings.Contains(text, "Pass a new idempotency_key") || !strings.Contains(text, "ask the user before sending the same text again") {
		t.Fatalf("a repeat of a queued message = %q %v, want no offer of a new key", text, out)
	}
}
