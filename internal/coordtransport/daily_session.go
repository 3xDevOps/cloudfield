package coordtransport

import "github.com/cloudfield-ai/cloudfield/internal/protocol"

func init() {
	ConfirmedMethods = append(ConfirmedMethods,
		protocol.MethodRunInterrupt, protocol.MethodRunOptionSet, protocol.MethodRunWake, protocol.MethodRunRelease,
		protocol.MethodRunWaitCancel, protocol.MethodLaunchWaitingCancel, protocol.MethodRunConversation, protocol.MethodRunChildrenAllow,
		protocol.MethodRunRepublish)
}
