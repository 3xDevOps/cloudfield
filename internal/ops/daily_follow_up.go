package ops

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type followUpInput struct {
	Action     string `json:"action"`
	RunID      string `json:"run_id,omitempty"`
	QuestionID string `json:"question_id,omitempty"`
	MessageID  string `json:"message_id,omitempty"`
	Outcome    string `json:"outcome,omitempty" jsonschema:"mark_reviewed: complete, later, not-yet; resolve_message: done, deleted"`
	Question   string `json:"question,omitempty" jsonschema:"side_ask's question"`
}

func init() {
	o := opOf("aether_session_follow_up", "Follow up on a session", "", false, nextRuns,
		"Use this when the user wants to mark a session reviewed, dismiss an ended session's question, ask a session a side question, or resolve or take back a room message.", followUp).
		enum("action", "mark_reviewed", "dismiss_question", "side_ask", "resolve_message", "take_back_message").
		enum("outcome", protocol.RunReviewComplete, protocol.RunReviewLater, protocol.RunReviewNotYet, string(protocol.RoomResolutionDone), string(protocol.RoomResolutionDeleted)).
		hints(true, false).offer(TierConfirmed).behindAccess().
		calling(protocol.MethodRunReview, protocol.MethodQuestionDismiss, protocol.MethodRunSideAsk, protocol.MethodRunRoomResolve, protocol.MethodRunRoomTakeBack)
	o.Daily = true
	Ops = append(Ops, o)
}

func followUp(ctx context.Context, c calls, in followUpInput) (string, any, error) {
	var method string
	var params any
	switch in.Action {
	case "mark_reviewed":
		method, params = protocol.MethodRunReview, protocol.RunReviewParams{RunID: in.RunID, Action: in.Outcome}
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
		return "", nil, invalid("action must be mark_reviewed, dismiss_question, side_ask, resolve_message or take_back_message")
	}
	var out json.RawMessage
	if err := c.act(ctx, method, params, &out); err != nil {
		return "", nil, err
	}
	return "Done: " + in.Action + ".", map[string]any{"action": in.Action, "result": out}, nil
}
