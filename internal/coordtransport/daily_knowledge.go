package coordtransport

import "github.com/3xDevOps/cloudfield/internal/protocol"

func init() {
	ConfirmedMethods = append(ConfirmedMethods, protocol.MethodDailyKnowledgePropose)
}
