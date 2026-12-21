package mcpbridge

import (
	"encoding/json"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A parent settles an ended subsession's kept checkout with a tool too.
func TestBridgeSettlesAKeptCheckout(t *testing.T) {
	status, err := json.Marshal(protocol.CoordStatusResult{RunID: "run-self", Capabilities: []string{protocol.MethodChildOptions}})
	if err != nil {
		t.Fatal(err)
	}
	results := map[string]string{
		"child.discard": `{"discarded":[{"branch":"cloudfield/b","reason":"a stash"}],"run_id":"run-b"}`,
		"child.keep":    `{"branches":[{"branch":"cloudfield/kept/run-b/stash/0","commit":"c","holds":"stash@{0}"}],"not_kept":"files git ignores","run_id":"run-b"}`,
	}
	coord := newFakeCoord(t, func(req protocol.Request) protocol.Response {
		if req.Method == protocol.MethodCoordStatus {
			return protocol.Response{Result: status}
		}
		return protocol.Response{Result: json.RawMessage(results[req.Method])}
	})
	cs := session(t, coord.path, nil)
	for tool, method := range map[string]string{"aether_subsession_discard": "child.discard", "aether_subsession_keep": "child.keep"} {
		var out json.RawMessage
		if res := callTool(t, cs, tool, map[string]string{"run_id": "run-b"}, &out); res.IsError || string(out) != results[method] {
			t.Errorf("%s = %s, want %s", tool, out, results[method])
		}
	}
}
