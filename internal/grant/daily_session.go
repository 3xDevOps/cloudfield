package grant

import "github.com/3xDevOps/cloudfield/internal/protocol"

// sessionControlMethods are the session actions the Assistant takes only
// from a card a person approves.
var sessionControlMethods = []string{
	protocol.MethodRunInterrupt, protocol.MethodRunOptionSet, protocol.MethodRunWake, protocol.MethodRunRelease,
	protocol.MethodRunWaitCancel, protocol.MethodLaunchWaitingCancel, protocol.MethodRunConversation, protocol.MethodRunChildrenAllow,
}

func init() {
	restricted = append(restricted, sessionControlMethods...)
}
