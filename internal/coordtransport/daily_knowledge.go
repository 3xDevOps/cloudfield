package coordtransport

import "github.com/cloudfield-ai/cloudfield/internal/protocol"

func init() {
	ConfirmedMethods = append(ConfirmedMethods, protocol.MethodDailyKnowledgePropose)
}
