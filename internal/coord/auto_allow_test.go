package coord

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// Nothing a session's own tools reach turns auto-allow on or answers its
// own permission request: cloudfield-internal, the session's MCP bridge and
// its hooks all speak to this socket, which serves none of these methods.
func TestRunsCannotTurnAutoAllowOnOrAnswerTheirOwnRequests(t *testing.T) {
	h := newHarness(t, 1)
	for _, method := range []string{protocol.MethodRunAutoAllowSet, protocol.MethodPermissionPromptsSet, protocol.MethodMemberAllowForNow, protocol.MethodServerAllowForNow, protocol.MethodRunInputRespond,
		protocol.MethodRunInputAnswer, protocol.MethodRunLaunch, protocol.MethodTemplateLaunch, protocol.MethodLaunchDefaultsSet} {
		params := json.RawMessage(`{"run_id":"` + string(h.run(0)) + `","state":"on","request_id":"r1","option_id":"allow","always":"session","permission_prompts":"allow"}`)
		resp := h.svc.handleParsed(context.Background(), h.run(0), protocol.Request{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: method, Params: params}, protocol.Response{})
		if resp.Error == nil || resp.Error.Code != protocol.CodeMethodNotFound {
			t.Errorf("%s from a session = %+v, want method not found", method, resp.Error)
		}
	}
}
