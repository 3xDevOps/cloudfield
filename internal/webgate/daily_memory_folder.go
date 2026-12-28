package webgate

import "github.com/cloudfield-ai/cloudfield/internal/protocol"

func init() {
	importMethods[protocol.MethodMemoryPush] = "memory folder"
}
