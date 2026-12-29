package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type workspaceAdminInput struct {
	Action string         `json:"action"`
	Params map[string]any `json:"params" jsonschema:"the method's fields (cloudfield_docs assistant-actions)"`
}

// adminActions are the actions of cloudfield_workspace_admin, in its enum's
// order, each with the method it calls.
var adminActions = [][2]string{
	{"template_save", protocol.MethodTemplateSave},
	{"template_delete", protocol.MethodTemplateDelete},
	{"schedule_save", protocol.MethodScheduleSave},
	{"schedule_delete", protocol.MethodScheduleDelete},
	{"note_remove", protocol.MethodMemoryRm},
	{"workspace_add", protocol.MethodWorkspaceAdd},
	{"workspace_import", protocol.MethodWorkspaceImport},
	{"workspace_delete", protocol.MethodWorkspaceDelete},
	{"settings", protocol.MethodWorkspaceSettings},
	{"origin", protocol.MethodWorkspaceOrigin},
	{"environment", protocol.MethodWorkspaceEnvironmentSet},
	{"mirror_warm", protocol.MethodWorkspaceMirrorWarm},
	{"mirror_refresh", protocol.MethodWorkspaceMirrorRefresh},
	{"mirror_adopt", protocol.MethodWorkspaceMirrorAdopt},
	{"mirror_disable", protocol.MethodWorkspaceMirrorDisable},
	{"mirror_configure", protocol.MethodWorkspaceMirrorConfigure},
	{"access_revoke", protocol.MethodWorkspaceAccessRevoke},
	{"subsessions", protocol.MethodChildSettings},
	{"notifications", protocol.MethodNotifyPrefsSet},
	{"rename", protocol.MethodMemberRename},
	{"color", protocol.MethodMemberColor},
	{"git_identity", protocol.MethodMemberGit},
	{"login_rename", protocol.MethodAgentLoginRename},
	{"linear_disconnect", protocol.MethodLinearDisconnect},
	{"slack_unlink", protocol.MethodSlackUnlink},
	{"connector_revoke", protocol.MethodConnectorRevoke},
	{"invitation_revoke", protocol.MethodMemberInvitationRevoke},
	{"grant_revoke", protocol.MethodGrantRevoke},
	{"rules", protocol.MethodAssistantRules},
	{"rule_revoke", protocol.MethodAssistantRuleRevoke},
}

func init() {
	Ops = append(Ops, actionsOp("cloudfield_workspace_admin", "Administer a workspace",
		"Use this when the member asks to add, import, delete or change a workspace, its templates, schedules or team notes, or their own settings, or to have you do less alone. A schedule then launches with no card.",
		adminActions))
}

// actionsOp is a confirmed tool behind assistant-actions whose action
// calls its method of actions with params.
func actionsOp(name, title, does string, actions [][2]string) Op {
	labels, enum, methods := make([]string, len(actions)), make([]any, len(actions)), make([]string, len(actions))
	for i, a := range actions {
		labels[i], enum[i], methods[i] = a[0], a[0], a[1]
	}
	op := opOf(name, title, "", false, nextWorkspaces, does, func(ctx context.Context, c calls, in workspaceAdminInput) (string, any, error) {
		for _, a := range actions {
			if a[0] != in.Action {
				continue
			}
			var out json.RawMessage
			if err := c.act(ctx, a[1], in.Params, &out); err != nil {
				return "", nil, err
			}
			var failed struct {
				Error string `json:"error"`
			}
			if json.Unmarshal(out, &failed) == nil && failed.Error != "" {
				return "", nil, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("%s did not finish: %s. Its reply: %s", in.Action, failed.Error, out)}
			}
			return fmt.Sprintf("Done: %s.", in.Action), map[string]any{"write": writeDone, "result": out}, nil
		}
		return "", nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("action %q is not one of %s", in.Action, strings.Join(labels, ", "))}
	}).enum("action", enum...).hints(true, false).offer(TierConfirmed).behindAccess().calling(methods...)
	op.Daily = true
	return op
}
