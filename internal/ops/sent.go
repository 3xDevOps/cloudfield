package ops

import (
	"context"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// noMessage is the state of a key the member has stored no message under,
// and keyTaken that of one stored with something else of theirs, which a
// message cannot use.
const (
	noMessage = "none"
	keyTaken  = "taken"
)

// writeUnknown is the write of a message whose delivery the server could
// not confirm: neither done nor known to have failed.
const writeUnknown = "unknown"

// writeFailed is the write of a message that was stored and not delivered.
const writeFailed = "failed"

// writeOf is what a stored message's state says of the write that made it.
func writeOf(m protocol.RoomMessage) string {
	switch m.State {
	case protocol.RoomMessageUncertain:
		if m.AgentDelivery == "delivered" {
			return writeDone
		}
		return writeUnknown
	case protocol.RoomMessageQueued:
		return writePending
	case protocol.RoomMessageNotSent, protocol.RoomMessageDenied, protocol.RoomMessageCancelled:
		return writeFailed
	}
	return writeDone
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
	var res protocol.RoomMessageListResult
	if err := c.read(ctx, protocol.MethodRunRoomList, protocol.RunRoomListParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, IdempotencyKey: key}, &res); err != nil {
		return "", nil, err
	}
	if !res.ByKey {
		// A server from before the lookup answers with the room's page.
		return "", nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "this server cannot look a message up by idempotency_key; update it"}
	}
	out := map[string]any{"run_id": r.ID, "idempotency_key": key, "url": links(info.DashboardURL).run(r.ID)}
	if len(res.Messages) == 0 {
		out["message"] = map[string]any{"state": noMessage}
		return fmt.Sprintf("No message of yours with that idempotency_key is stored for session %s: it was not sent, unless a call with it is still running. Sending it again to this session with the same key, as you, is safe.", r.ID), out, nil
	}
	m := res.Messages[0]
	if len(res.Messages) != 1 || m.ActorID != info.Member.ID || m.IdempotencyKey != key {
		return "", nil, &protocol.Error{Code: protocol.CodeInternal, Message: "the server answered the lookup with a message that is not the one asked for"}
	}
	if m.Via == domain.ViaAgentMail || m.Kind == protocol.RoomMessageSystem {
		// The server files its wake notices under the session's owner.
		out["message"] = map[string]any{"state": keyTaken, "kind": "notice"}
		return fmt.Sprintf("That idempotency_key belongs to a notice the server wrote in session %s, not to a message you sent its agent. A message needs another key.", r.ID), out, nil
	}
	if m.Kind != protocol.RoomMessageSteerRequest {
		// Keys are one space for all a member posts to a session.
		out["message"] = map[string]any{"state": keyTaken, "kind": m.Kind}
		return fmt.Sprintf("That idempotency_key belongs to a %s you posted in session %s, not to a message to its agent. A message needs another key: sent with this one, it returns the %s and delivers nothing.", m.Kind, r.ID, m.Kind), out, nil
	}
	row := map[string]any{"state": m.State, "write": writeOf(m), "stored_at": m.CreatedAt}
	if m.DeliverAfter != nil {
		row["deliver_after"] = *m.DeliverAfter
	}
	if m.DeliveredAt != nil {
		row["delivered_at"] = *m.DeliveredAt
	}
	if m.AgentDelivery != "" {
		row["agent_delivery"] = m.AgentDelivery
	}
	out["message"] = row
	untrusted := map[string]any{}
	summary := fmt.Sprintf("Your message to session %s with that idempotency_key is %s.", r.ID, m.State)
	switch m.State {
	case protocol.RoomMessageSent:
		if m.AgentDelivery == "queued" {
			summary += " It is handed over and queued for the agent; the server has not recorded the agent taking it (agent_delivery queued)."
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
		summary += " It is stored as not delivered; the reason is under untrusted.failure. Read it before sending again, which takes a new idempotency_key: some reasons, such as a steer the agent received and the server then stopped, do not mean the agent never saw it."
	case protocol.RoomMessageUncertain:
		if m.AgentDelivery == "delivered" {
			summary += " The stored record also says the agent took it (agent_delivery delivered): do not send it again."
			break
		}
		summary += " The server could not confirm that the agent received it, or is delivering it right now: read this again shortly. If it stays uncertain, this record cannot say whether it was delivered. The session's history may: a notice that a steered message was stopped, or the agent acting on it; a prompt with its text alone does not, since the server records a prompt before the agent accepts it. Sending it again could deliver it twice: tell the user, and send it again only on their word."
	}
	// An uncertain message's stored failure only repeats that it is.
	if m.Failure != nil && m.State != protocol.RoomMessageUncertain {
		m.Failure.Message = clip(m.Failure.Message, 1024)
		untrusted["failure"] = m.Failure
	}
	if len(untrusted) > 0 {
		out["untrusted"] = untrusted
	}
	return summary, out, nil
}
