package ops

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type followUpInput struct {
	Action     string `json:"action"`
	RunID      string `json:"run_id,omitempty"`
	QuestionID string `json:"question_id,omitempty"`
	MessageID  string `json:"message_id,omitempty"`
	Outcome    string `json:"outcome,omitempty" jsonschema:"resolve_message: done, deleted"`
	Question   string `json:"question,omitempty" jsonschema:"side_ask's question"`
}

func init() {
	o := opOf("cloudfield_session_follow_up", "Follow up on a session", "", false, nextRuns,
		"Use this when the user wants to dismiss an ended session's question, ask a session a side question, or resolve or take back a room message.", followUp).
		enum("action", "dismiss_question", "side_ask", "resolve_message", "take_back_message").
		enum("outcome", string(protocol.RoomResolutionDone), string(protocol.RoomResolutionDeleted)).
		hints(true, false).offer(TierConfirmed).behindAccess().
		calling(protocol.MethodQuestionDismiss, protocol.MethodRunSideAsk, protocol.MethodRunRoomResolve, protocol.MethodRunRoomTakeBack)
	o.Daily = true
	Ops = append(Ops, o)
}

func followUp(ctx context.Context, c calls, in followUpInput) (string, any, error) {
	var method string
	var params any
	switch in.Action {
	case "dismiss_question":
		method, params = protocol.MethodQuestionDismiss, protocol.QuestionDismissParams{QuestionID: in.QuestionID}
	case "side_ask":
		// One key per request: the card that request raises runs once, and
		// the same question asked again is asked again.
		key := make([]byte, 16)
		_, _ = rand.Read(key)
		method, params = protocol.MethodRunSideAsk, protocol.RunSideAskParams{RunID: in.RunID, Question: in.Question, IdempotencyKey: "assistant-side-" + hex.EncodeToString(key)}
	case "resolve_message":
		method, params = protocol.MethodRunRoomResolve, protocol.RunRoomResolveParams{MessageID: in.MessageID, Outcome: protocol.RoomResolution(in.Outcome)}
	case "take_back_message":
		method, params = protocol.MethodRunRoomTakeBack, protocol.RunRoomTakeBackParams{MessageID: in.MessageID}
	default:
		return "", nil, invalid("action must be dismiss_question, side_ask, resolve_message or take_back_message")
	}
	var out json.RawMessage
	if err := c.act(ctx, method, params, &out); err != nil {
		return "", nil, err
	}
	return "Done: " + in.Action + ".", map[string]any{"action": in.Action, "result": out}, nil
}
