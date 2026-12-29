package ops

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// noMessage is the state of a key the member has stored no message under,
// and keyTaken that of one stored with something else of theirs, which a
// message cannot use.
const (
	noMessage = "none"
	keyTaken  = "taken"
)

// writeUnknown is the write of a message whose record cannot say whether
// the agent has it: neither done nor known to have failed.
const writeUnknown = "unknown"

// writeFailed is the write of a message stored as never delivered.
const writeFailed = "failed"

// neverReached reports whether a not_sent message's failure is one the
// server records only before anything is written to the agent. The others
// do not prove the agent never had the message: agent_refused and
// agent_disconnected follow a handover, and session_unavailable is also
// stored when the agent's connection closes during the write.
func neverReached(f *protocol.RoomMessageFailure) bool {
	if f == nil {
		return false
	}
	switch f.Code {
	case "session_protected", "unsupported_image", "steer_denied", "access_revoked", "control_changed", "prompt_not_sent":
		return true
	}
	return false
}

// heldUntil says, by the cause a server with protocol.FeatureSandbox gives a
// message that waits for the agent, what it waits for and what brings that.
// A message that waits for a conversation carries awaits_conversation too
// and is worded from that.
var heldUntil = map[string]string{
	protocol.RoomCauseSandbox: "the session's sandbox is not up, and the message reaches the agent once it is. " +
		"cloudfield_get_session says whether one is starting; cloudfield_resume_session starts one when none is, as after a pause or a start that failed",
	protocol.RoomCauseAgentNotRunning: "the session's agent is not running in its terminal, and the message reaches the agent once it runs. " +
		"cloudfield_resume_session starts it again on its recorded conversation, or a person chooses Start a new conversation on the session's page",
}

// deliverNowFailed reports the failure the server stores on a queued message
// whose steer into the running turn, repeated by its sender, failed.
func deliverNowFailed(f *protocol.RoomMessageFailure) bool {
	return f != nil && f.Code == "write_uncertain" && strings.HasPrefix(f.Message, "deliver now:")
}

// agentGone reports the failure of a message whose agent disconnected
// before the server confirmed it took the message.
func agentGone(f *protocol.RoomMessageFailure) bool {
	return f != nil && f.Code == "agent_disconnected"
}

// writeOf is what a stored message's state says of the write that made it.
func writeOf(m protocol.RoomMessage) string {
	switch m.State {
	case protocol.RoomMessageUncertain:
		return writeUnknown
	case protocol.RoomMessageQueued:
		return writePending
	case protocol.RoomMessageNotSent:
		if neverReached(m.Failure) {
			return writeFailed
		}
		return writeUnknown
	case protocol.RoomMessageDenied, protocol.RoomMessageCancelled:
		return writeFailed
	}
	return writeDone
}

// keyHolder is what the member's row under a key is when it is not a
// message to the agent, which a message then cannot use the key for: a
// notice the server filed under the session's owner, or a reply or comment.
func keyHolder(m protocol.RoomMessage) (kind string, taken bool) {
	switch {
	case m.Via == domain.ViaAgentMail || m.Kind == protocol.RoomMessageSystem:
		return "notice", true
	case m.Kind != "" && m.Kind != protocol.RoomMessageSteerRequest:
		return string(m.Kind), true
	}
	return "", false
}

// markSender puts on row what sent the message besides its member:
// from_assistant for exactly domain.ViaAssistant, or the connector client.
func markSender(row map[string]any, via string) {
	switch via {
	case "", domain.ViaAgentMail:
	case domain.ViaAssistant:
		row["from_assistant"] = true
	default:
		row["connector"] = via
	}
}

// messageStatus is what became of the message the calling member sent run
// under an idempotency key: its stored state, or that none is stored. The
// server looks the key up under the caller alone, so another member's key
// answers as one nobody used.
func messageStatus(ctx context.Context, c calls, r protocol.Run, key string) (string, any, error) {
	info, err := serverInfo(ctx, c.read)
	if err != nil {
		return "", nil, err
	}
	// Asked before the lookup, so that a delivery that stores its message
	// between the two is found and not answered as none.
	running, failed := delivering(deliveryID(info.Member.ID, r.ID, key))
	var res protocol.RoomMessageListResult
	if err := c.read(ctx, protocol.MethodRunRoomList, protocol.RunRoomListParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, IdempotencyKey: key}, &res); err != nil {
		return "", nil, err
	}
	if !res.ByKey {
		// A server from before the lookup answers with the room's page.
		return "", nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "this server cannot look a message up by idempotency_key; update it"}
	}
	out := map[string]any{"run_id": r.ID, "idempotency_key": key, "member_id": info.Member.ID, "url": links(info.DashboardURL).run(r.ID)}
	if len(res.Messages) == 0 {
		if running {
			out["message"] = map[string]any{"state": "accepted", "write": writePending}
			return fmt.Sprintf("Your message to session %s with that idempotency_key is accepted and still being delivered: the call that sent it is still running and has stored nothing yet. Read this again shortly; do not send it again.", r.ID), out, nil
		}
		out["message"] = map[string]any{"state": noMessage}
		if failed != nil {
			out["untrusted"] = map[string]any{"failure": map[string]any{"message": clip(failed.Error(), 1024)}}
			return fmt.Sprintf("The call that sent your message to session %s with that idempotency_key ended with an error before the server stored the message, so that call sent nothing. The error is under untrusted.failure. "+
				"If another call with this key is under way it may still deliver; sending it again with the same key delivers it at most once.", r.ID), out, nil
		}
		return fmt.Sprintf("No message with that idempotency_key is stored for session %s under your member ID %s, so far. That is not proof it was not sent: the call that sent it may still be running, be held by a gateway, or wait for an approval card. "+
			"Repeating that same call, as that member, with that key, delivers it at most once. A message sent as another member, such as one since merged into yours, is not found here: do not send it again under a new key on the strength of this.", r.ID, info.Member.ID), out, nil
	}
	m := res.Messages[0]
	if len(res.Messages) != 1 || m.ActorID != info.Member.ID || m.IdempotencyKey != key {
		return "", nil, &protocol.Error{Code: protocol.CodeInternal, Message: "the server answered the lookup with a message that is not the one asked for"}
	}
	if kind, taken := keyHolder(m); taken {
		row := map[string]any{"state": keyTaken, "kind": kind}
		markSender(row, m.Via)
		out["message"] = row
		if kind == "notice" {
			return fmt.Sprintf("That idempotency_key belongs to a notice the server wrote in session %s, not to a message you sent its agent. A message needs another key.", r.ID), out, nil
		}
		return fmt.Sprintf("That idempotency_key belongs to a %s you posted in session %s, not to a message to its agent. A message needs another key: sent with this one, it delivers nothing.", kind, r.ID), out, nil
	}
	took := m.State == protocol.RoomMessageUncertain && m.AgentDelivery == "delivered"
	row := map[string]any{"state": m.State, "write": writeOf(m), "stored_at": m.CreatedAt}
	markSender(row, m.Via)
	if m.DeliverAfter != nil && m.State == protocol.RoomMessageQueued {
		row["deliver_after"] = *m.DeliverAfter
	}
	// A message the server later stored as not sent keeps the time it was
	// handed over.
	if m.DeliveredAt != nil && m.State == protocol.RoomMessageSent {
		row["delivered_at"] = *m.DeliveredAt
	}
	if m.AgentDelivery != "" && (m.State == protocol.RoomMessageSent || took) {
		row["agent_delivery"] = m.AgentDelivery
	}
	if m.BehindTurnSince != "" {
		row["behind_turn_since"] = m.BehindTurnSince
	}
	if m.AwaitsConversation {
		row["awaits_conversation"] = true
	}
	// The server keeps a cause on a message the agent has since taken.
	held := m.AgentDelivery == "queued" && m.Cause != ""
	if held {
		row["cause"] = m.Cause
	}
	out["message"] = row
	untrusted := map[string]any{}
	summary := fmt.Sprintf("Your message to session %s with that idempotency_key is %s.", r.ID, m.State)
	switch m.State {
	case protocol.RoomMessageSent:
		if m.AgentDelivery == "queued" {
			summary += " It is handed over and queued for the agent; the server has not recorded the agent taking it (agent_delivery queued)."
		}
		if m.BehindTurnSince != "" {
			summary += fmt.Sprintf(" It is queued behind a turn running since %s.", m.BehindTurnSince)
		}
		switch {
		case m.AwaitsConversation:
			summary += " The session has no conversation open, since its agent did not restore the last one: the message reaches the agent once a person chooses Retry or Start a new conversation on the session's page. Do not send it again."
		case held && heldUntil[m.Cause] != "":
			summary += " It is held: " + heldUntil[m.Cause] + ". Do not send it again."
		case m.BehindTurnSteerable:
			summary += " While you are in control of the session, repeating your cloudfield_message_session call with this idempotency_key and steer: true delivers it into that turn now; only its sender can, and a new key would send it twice."
		case m.BehindTurnSince != "":
			summary += " It is delivered when the turn ends."
		}
	case protocol.RoomMessageDenied:
		summary += " The member in control of the session declined it; it was not delivered. Ask the user before sending it again, which takes a new idempotency_key."
	case protocol.RoomMessageCancelled:
		summary += " It was cancelled before it was delivered. Ask the user before sending it again, which takes a new idempotency_key."
	case protocol.RoomMessageQueued:
		summary += " It is stored and not yet delivered."
		if m.DeliverAfter != nil {
			summary += fmt.Sprintf(" The member in control can approve or deny it while it is queued; from %s the server delivers it on its own.", *m.DeliverAfter)
		}
	case protocol.RoomMessageNotSent:
		if neverReached(m.Failure) {
			summary += " The server did not deliver it; the reason is under untrusted.failure. Sending it again takes a new idempotency_key."
			break
		}
		summary += " The server stored it as not sent, for a reason (under untrusted.failure) that does not prove the agent never received it: it can be recorded after the message was handed over or while it was. " +
			"Sending it again, which takes a new idempotency_key, could deliver it twice: tell the user, and send it again only on their word."
	case protocol.RoomMessageUncertain:
		if took {
			summary += " The server did not confirm the write, but it recorded the handover to the agent (agent_delivery delivered): do not send it again."
			break
		}
		summary += " The server could not confirm that the agent received it, or is delivering it right now: read this again shortly. If it stays uncertain, this record cannot say whether it was delivered. The session's history may: a notice that a steered message was stopped, or the agent acting on it; a prompt with its text alone does not, since the server records a prompt before the agent accepts it. Sending it again could deliver it twice: tell the user, and send it again only on their word."
		if deliverNowFailed(m.Failure) {
			summary += " Its steer into the running turn failed with the error under untrusted.failure."
		}
		if agentGone(m.Failure) {
			summary += " The agent disconnected before the server confirmed it took the message; it may have it (the error is under untrusted.failure)."
		}
	}
	// An uncertain message's stored failure only repeats that it is, unless
	// a deliver now steer failed with it or the agent disconnected on it.
	if m.Failure != nil && (m.State != protocol.RoomMessageUncertain || deliverNowFailed(m.Failure) || agentGone(m.Failure)) {
		m.Failure.Message = clip(m.Failure.Message, 1024)
		untrusted["failure"] = m.Failure
	}
	if len(untrusted) > 0 {
		out["untrusted"] = untrusted
	}
	return summary, out, nil
}
