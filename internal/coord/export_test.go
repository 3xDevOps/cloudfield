package coord

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// A session cannot export or import its owner's preferences and notes, or
// their sign-ins: the coordination socket does not serve the methods.
func TestRunsCannotExport(t *testing.T) {
	h := newHarness(t, 1)
	for _, method := range []string{protocol.MethodMemberExport, protocol.MethodMemberImport, protocol.MethodMemberSignInsExport, protocol.MethodMemberSignInsImport} {
		resp := h.svc.handleParsed(context.Background(), h.run(0), protocol.Request{JSONRPC: "2.0", ID: json.RawMessage("1"),
			Method: method, Params: json.RawMessage("{}")}, protocol.Response{})
		if resp.Error == nil || resp.Error.Code != protocol.CodeMethodNotFound {
			t.Fatalf("%s from a session = %+v, want method not found", method, resp.Error)
		}
	}
}
