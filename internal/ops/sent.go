package ops

import (
	"context"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// noMessage is the state of a key the member has stored no message under.
const noMessage = "none"

// writeUnknown is the write of a message whose delivery the server could
// not confirm: neither done nor known to have failed.
const writeUnknown = "unknown"

// writeOf is what a stored message's state says of the write that made it:
// pending while it waits for the member in control, as the message tool
// says it.
func writeOf(m protocol.RoomMessage) string {
	switch {
	case m.State == protocol.RoomMessageUncertain:
		return writeUnknown
	case m.State == protocol.RoomMessageQueued && m.DeliverAfter != nil:
		return writePending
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
	out := map[string]any{"run_id": r.ID, "idempotency_key": key, "url": links(info.DashboardURL).run(r.ID)}
	if len(res.Messages) == 0 {
		out["message"] = map[string]any{"state": noMessage}
		return fmt.Sprintf("No message of yours with that idempotency_key is stored for session %s: it was not sent, unless a call with it is still running. Sending it again with the same key is safe.", r.ID), out, nil
	}
	m := res.Messages[0]
	if len(res.Messages) != 1 || m.ActorID != info.Member.ID || m.IdempotencyKey != key {
		// A server from before the lookup answers with the room's page.
		return "", nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "this server cannot look a message up by idempotency_key; update it"}
	}
	row := map[string]any{"state": m.State, "write": writeOf(m), "sent_at": m.CreatedAt}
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
			summary += " The agent holds it behind the turn it is running and has not read it yet (agent_delivery queued)."
		}
	case protocol.RoomMessageDenied:
		summary += " The member in control of the session declined it; it was not delivered. A new idempotency_key sends it again, since this one returns this answer."
	case protocol.RoomMessageCancelled:
		summary += " It was cancelled before it was delivered. A new idempotency_key sends it again, since this one returns this answer."
	case protocol.RoomMessageQueued:
		summary += " It is stored and not yet delivered."
		if m.DeliverAfter != nil {
			summary += fmt.Sprintf(" The member in control can approve or deny it, else it is delivered at %s.", *m.DeliverAfter)
		}
	case protocol.RoomMessageNotSent:
		summary += " It was not delivered; the reason is under untrusted.failure. A new idempotency_key sends it again, since this one returns this refusal."
	case protocol.RoomMessageUncertain:
		summary += " The server could not confirm that the agent received it, or is delivering it right now: read this again shortly. If it stays uncertain, whether it was delivered is not known and cannot be settled from what the server stores, which records a prompt before the agent accepts it. aether_session_history with view messages shows whether the agent acted on it; send it again only if it did not."
	}
	if m.Failure != nil {
		m.Failure.Message = clip(m.Failure.Message, 1024)
		untrusted["failure"] = m.Failure
	}
	if len(untrusted) > 0 {
		out["untrusted"] = untrusted
	}
	return summary, out, nil
}
