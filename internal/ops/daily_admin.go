package ops

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type workspaceAdminInput struct {
	Action string          `json:"action"`
	Params json.RawMessage `json:"params" jsonschema:"the method's fields (aether_docs assistant-actions)"`
}

// adminActions are the methods aether_workspace_admin calls, by action.
var adminActions = map[string]string{
	"template_save":   protocol.MethodTemplateSave,
	"template_delete": protocol.MethodTemplateDelete,
	"schedule_save":   protocol.MethodScheduleSave,
	"schedule_delete": protocol.MethodScheduleDelete,
	"note_remove":     protocol.MethodMemoryRm,
}

func init() {
	op := opOf("aether_workspace_admin", "Administer a workspace", "", false, nextWorkspaces,
		"Use this when the member asks to save or delete a template or schedule, or remove a team note. A schedule then launches with no card.", workspaceAdmin).
		enum("action", "template_save", "template_delete", "schedule_save", "schedule_delete", "note_remove").
		hints(true, false).offer(TierConfirmed).behindAccess().
		calling(protocol.MethodTemplateSave, protocol.MethodTemplateDelete, protocol.MethodScheduleSave, protocol.MethodScheduleDelete, protocol.MethodMemoryRm)
	op.Daily = true
	Ops = append(Ops, op)
}

func workspaceAdmin(ctx context.Context, c calls, in workspaceAdminInput) (string, any, error) {
	method, ok := adminActions[in.Action]
	if !ok {
		return "", nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("action %q is not one of template_save, template_delete, schedule_save, schedule_delete, note_remove", in.Action)}
	}
	var out json.RawMessage
	if err := c.act(ctx, method, in.Params, &out); err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("Done: %s.", in.Action), map[string]any{"write": writeDone, "result": out}, nil
}
