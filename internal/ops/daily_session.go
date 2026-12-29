package ops

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type sessionControlInput struct {
	Action       string `json:"action"`
	RunID        string `json:"run_id" jsonschema:"the session; cancel_launch: the waiting launch"`
	Model        string `json:"model,omitempty" jsonschema:"set_model"`
	Effort       string `json:"effort,omitempty" jsonschema:"set_model"`
	WaitID       string `json:"wait_id,omitempty" jsonschema:"cancel_wait: from cloudfield_get_session"`
	Conversation string `json:"conversation,omitempty"`
	Subsessions  string `json:"subsessions,omitempty"`
}

// sessionControls are the actions of cloudfield_session_control: the method
// each calls, its params, and what its reply says it did to %s, the id.
var sessionControls = map[string]struct {
	method string
	params func(in sessionControlInput) any
	did    string
}{
	"interrupt": {protocol.MethodRunInterrupt, runIDOnly, "Stopped the turn of session %s."},
	"set_model": {protocol.MethodRunOptionSet, func(in sessionControlInput) any {
		return protocol.RunOptionSetParams{RunID: in.RunID, Model: in.Model, Effort: in.Effort}
	}, "Changed the model or effort of session %s."},
	"wake":    {protocol.MethodRunWake, runIDOnly, "Resumed session %s."},
	"release": {protocol.MethodRunRelease, runIDOnly, "Freed the sandbox of session %s."},
	"cancel_wait": {protocol.MethodRunWaitCancel, func(in sessionControlInput) any {
		return protocol.RunWaitCancelParams{RunID: in.RunID, WaitID: in.WaitID}
	}, "Cancelled a wait of session %s."},
	"cancel_launch": {protocol.MethodLaunchWaitingCancel, func(in sessionControlInput) any {
		return protocol.LaunchWaitingCancelParams{ID: in.RunID}
	}, "Cancelled waiting launch %s."},
	"conversation": {protocol.MethodRunConversation, func(in sessionControlInput) any {
		return protocol.RunConversationParams{RunID: in.RunID, Action: in.Conversation}
	}, "Opened the conversation of session %s."},
	"subsessions": {protocol.MethodRunChildrenAllow, func(in sessionControlInput) any {
		children := in.Subsessions
		if children == "default" {
			children = ""
		}
		return protocol.RunChildrenAllowParams{RunID: in.RunID, Children: children}
	}, "Set the subsessions of session %s."},
	"republish": {protocol.MethodRunRepublish, runIDOnly, "Tried again to publish the branches of session %s."},
}

func runIDOnly(in sessionControlInput) any { return protocol.RunIDParams{RunID: in.RunID} }

func init() {
	op := opOf("cloudfield_session_control", "Control a session", "", false, "",
		"Use this when the user wants a live session's turn stopped (interrupt), its model or effort changed (set_model), a sleeping session woken (wake), "+
			"its sandbox freed while it stays open (release), a wait cancelled (cancel_wait), a launch waiting for room cancelled (cancel_launch), "+
			"its lost conversation retried or replaced (conversation), its subsessions turned on or off (subsessions), "+
			"or an ended session's unpublished branches published again (republish). Every action shows its card first.",
		controlSession).
		enum("action", "interrupt", "set_model", "wake", "release", "cancel_wait", "cancel_launch", "conversation", "subsessions", "republish").
		enum("conversation", protocol.RunConversationRetry, protocol.RunConversationNew).
		enum("subsessions", "on", "off", "default").
		hints(true, false).offer(TierConfirmed).behindAccess().
		calling(protocol.MethodRunInterrupt, protocol.MethodRunOptionSet, protocol.MethodRunWake, protocol.MethodRunRelease,
			protocol.MethodRunWaitCancel, protocol.MethodLaunchWaitingCancel, protocol.MethodRunConversation, protocol.MethodRunChildrenAllow,
			protocol.MethodRunRepublish)
	op.Daily = true
	Ops = append(Ops, op)
}

func controlSession(ctx context.Context, c calls, in sessionControlInput) (string, any, error) {
	a, ok := sessionControls[in.Action]
	if !ok {
		return "", nil, invalid("action %q is not one of interrupt, set_model, wake, release, cancel_wait, cancel_launch, conversation, subsessions, republish", in.Action)
	}
	var result json.RawMessage
	if err := c.act(ctx, a.method, a.params(in), &result); err != nil {
		return "", nil, err
	}
	out := map[string]any{"run_id": in.RunID, "action": in.Action}
	if len(result) > 0 && string(result) != "{}" {
		out["result"] = result
	}
	return fmt.Sprintf(a.did, in.RunID), out, nil
}
