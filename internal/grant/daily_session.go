package grant

import "github.com/cloudfield-ai/cloudfield/internal/protocol"

// sessionControlMethods are the session actions the Assistant takes only
// from a card a person approves.
var sessionControlMethods = []string{
	protocol.MethodRunInterrupt, protocol.MethodRunOptionSet, protocol.MethodRunWake, protocol.MethodRunRelease,
	protocol.MethodRunWaitCancel, protocol.MethodLaunchWaitingCancel, protocol.MethodRunConversation, protocol.MethodRunChildrenAllow,
	protocol.MethodRunRepublish,
}

func init() {
	restricted = append(restricted, sessionControlMethods...)
}
