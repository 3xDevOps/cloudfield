package ops

import (
	"context"
	"fmt"
	"strings"
	"time"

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
		return fmt.Sprintf("No message of yours with idempotency_key %s is stored for session %s: it was not sent, unless a call with it is still running. Sending it again with the same key is safe.", key, r.ID), out, nil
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
	summary := fmt.Sprintf("Your message to session %s with idempotency_key %s is %s.", r.ID, key, m.State)
	switch m.State {
	case protocol.RoomMessageQueued:
		summary += " It is stored and not yet delivered."
		if m.DeliverAfter != nil {
			summary += fmt.Sprintf(" The member in control can approve or deny it, else it is delivered at %s.", *m.DeliverAfter)
		}
	case protocol.RoomMessageNotSent:
		summary += " It was not delivered; the reason is under untrusted.failure. A new idempotency_key sends it again, since this one returns this refusal."
	case protocol.RoomMessageUncertain:
		seen, err := promptStored(ctx, c.read, r, m)
		switch {
		case err != nil:
			row["in_conversation_error"] = err.Error()
			summary += " The server could not confirm that the agent received it, and reading the session's conversation to check failed."
		case seen > 0:
			row["in_conversation_seq"] = seen
			summary += fmt.Sprintf(" The server could not confirm that the agent received it, but the session's stored conversation holds a prompt with its text, written after it was sent, at item %d: it was delivered.", seen)
		case r.ACP:
			summary += fmt.Sprintf(" The server could not confirm that the agent received it, and the newest %d stored items of the session's conversation hold no prompt with its text. Whether it was delivered is not known; this cannot be settled from here.", scanPage*scanPages)
		default:
			summary += " The server could not confirm that the agent received it. The session runs in a terminal, whose history does not record prompts apart from output, so whether it was delivered is not known; its terminal shows what was typed."
		}
	}
	if m.Failure != nil {
		m.Failure.Message = clip(m.Failure.Message, 1024)
		out["untrusted"] = map[string]any{"failure": m.Failure}
	}
	return summary, out, nil
}

// promptStored is the seq of the prompt with the message's text in the
// run's stored conversation, written at or after the message was sent, or
// zero when the newest items hold none or the run stores no conversation.
func promptStored(ctx context.Context, read Call, r protocol.Run, m protocol.RoomMessage) (int64, error) {
	if !r.ACP || strings.TrimSpace(m.Body) == "" {
		return 0, nil
	}
	sent, err := time.Parse(time.RFC3339Nano, m.CreatedAt)
	if err != nil {
		return 0, fmt.Errorf("the message's time %q: %w", m.CreatedAt, err)
	}
	// The message's time can be to the second; an item of that second counts.
	sent = sent.Truncate(time.Second)
	var before int64
	for page := 0; page < scanPages; page++ {
		items, res, err := itemsBefore(ctx, read, r.ID, before, scanPage)
		if err != nil {
			return 0, err
		}
		for i := len(items) - 1; i >= 0; i-- {
			it := items[i]
			if at, err := time.Parse(time.RFC3339Nano, it.Time); err == nil && at.Before(sent) {
				return 0, nil
			}
			if it.Kind != "message" || it.Message == nil || it.Message.Role != "user" {
				continue
			}
			// An item the server sent shortened holds the start of its text.
			if text := it.Message.Text; strings.Contains(text, m.Body) || (it.short && text != "" && strings.Contains(m.Body, text)) {
				return it.Seq, nil
			}
		}
		if len(items) == 0 || items[0].Seq <= res.OldestSeq {
			return 0, nil
		}
		before = items[0].Seq
	}
	return 0, nil
}
