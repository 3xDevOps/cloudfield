package grant

import "github.com/3xDevOps/cloudfield/internal/protocol"

func init() {
	restricted = append(restricted, protocol.MethodTemplateSave, protocol.MethodTemplateDelete, protocol.MethodScheduleSave, protocol.MethodScheduleDelete, protocol.MethodMemoryRm)
}
