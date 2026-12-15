package grant

import "github.com/3xDevOps/cloudfield/internal/protocol"

func init() {
	restricted = append(restricted, protocol.MethodDailyKnowledgePropose)
}
