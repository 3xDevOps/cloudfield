package mcpbridge

import (
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// A parent discards an ended subsession's kept checkout with a tool too.
func TestBridgeDiscardsAKeptCheckout(t *testing.T) {
	status, err := json.Marshal(protocol.CoordStatusResult{RunID: "run-self", Capabilities: []string{protocol.MethodChildOptions}})
	if err != nil {
		t.Fatal(err)
	}
	const result = `{"discarded":[{"branch":"cloudfield/b","reason":"a stash"}],"run_id":"run-b"}`
	coord := newFakeCoord(t, func(req protocol.Request) protocol.Response {
		switch req.Method {
		case protocol.MethodCoordStatus:
			return protocol.Response{Result: status}
		case "child.discard":
			return protocol.Response{Result: json.RawMessage(result)}
		}
		return protocol.Response{Error: &protocol.Error{Code: protocol.CodeMethodNotFound, Message: req.Method}}
	})
	cs := session(t, coord.path, nil)
	var out json.RawMessage
	if res := callTool(t, cs, "cloudfield_subsession_discard", map[string]string{"run_id": "run-b"}, &out); res.IsError || string(out) != result {
		t.Errorf("cloudfield_subsession_discard = %s, want %s", out, result)
	}
}
