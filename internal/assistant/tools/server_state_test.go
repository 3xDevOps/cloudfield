package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestUpdateStatusRefreshIsRefusedOnTheSocket: refresh runs a release
// check and moves its schedule, so the socket refuses a
// server.update_status that sets it, in any case, before the call; a plain
// status read is served.
func TestUpdateStatusRefreshIsRefusedOnTheSocket(t *testing.T) {
	fc := &cannedCaller{}
	sock := serveServer(t, &Server{Caller: fc, Member: "m1", Access: true, AdmitRead: allowReads})
	for _, params := range []string{`{"refresh":true}`, `{"Refresh":true}`, `{"refresh":false}`} {
		err := coordtransport.Call(t.Context(), sock, protocol.MethodServerUpdateStatus, json.RawMessage(params), nil)
		if rpcCode(t, err) != protocol.CodeInvalidParams || !strings.Contains(strings.ToLower(err.Error()), "refresh") {
			t.Fatalf("server.update_status %s = %v, want refresh refused", params, err)
		}
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("a refresh reached the server: %v", got)
	}
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodServerUpdateStatus, json.RawMessage(`{}`), nil); err != nil {
		t.Fatalf("server.update_status {} = %v", err)
	}
	if got := fc.called(); len(got) != 1 || got[0] != protocol.MethodServerUpdateStatus {
		t.Fatalf("calls = %v, want one server.update_status", got)
	}
}
