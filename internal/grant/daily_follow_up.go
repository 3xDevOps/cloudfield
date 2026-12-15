package grant

import "github.com/3xDevOps/cloudfield/internal/protocol"

// DailyFollowUpMethods are the follow-ups to a session's report or
// question the Assistant offers behind assistant-actions, each on a card.
var DailyFollowUpMethods = []string{protocol.MethodRunReview, protocol.MethodQuestionDismiss, protocol.MethodRunSideAsk,
	protocol.MethodRunRoomResolve, protocol.MethodRunRoomTakeBack}

func init() {
	restricted = append(restricted, DailyFollowUpMethods...)
}
