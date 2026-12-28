package grant

import "github.com/cloudfield-ai/cloudfield/internal/protocol"

func init() {
	restricted = append(restricted, protocol.MethodDailyKnowledgePropose)
}
