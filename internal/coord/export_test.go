package coord

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A session cannot export its owner's preferences and notes: the
// coordination socket does not serve the method.
func TestRunsCannotExport(t *testing.T) {
	h := newHarness(t, 1)
	resp := h.svc.handleParsed(context.Background(), h.run(0), protocol.Request{JSONRPC: "2.0", ID: json.RawMessage("1"),
		Method: protocol.MethodMemberExport, Params: json.RawMessage("{}")}, protocol.Response{})
	if resp.Error == nil || resp.Error.Code != protocol.CodeMethodNotFound {
		t.Fatalf("%s from a session = %+v, want method not found", protocol.MethodMemberExport, resp.Error)
	}
}
