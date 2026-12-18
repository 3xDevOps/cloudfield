package webgate

import "github.com/3xDevOps/cloudfield/internal/protocol"

func init() {
	importMethods[protocol.MethodMemoryPush] = "memory folder"
}
