package grant

import "github.com/cloudfield-ai/cloudfield/internal/protocol"

// DailyFollowUpMethods are the follow-ups to a session's question or
// room the Assistant offers behind assistant-actions, each on a card.
var DailyFollowUpMethods = []string{protocol.MethodQuestionDismiss, protocol.MethodRunSideAsk,
	protocol.MethodRunRoomResolve, protocol.MethodRunRoomTakeBack}

func init() {
	restricted = append(restricted, DailyFollowUpMethods...)
}
