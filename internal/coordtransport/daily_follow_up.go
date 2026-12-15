package coordtransport

import "github.com/3xDevOps/cloudfield/internal/protocol"

func init() {
	ConfirmedMethods = append(ConfirmedMethods, protocol.MethodRunReview, protocol.MethodQuestionDismiss, protocol.MethodRunSideAsk,
		protocol.MethodRunRoomResolve, protocol.MethodRunRoomTakeBack)
}
