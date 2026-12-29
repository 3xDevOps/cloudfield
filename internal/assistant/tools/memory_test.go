package tools

import (
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// Undo is the person's, on the control channel: the Assistant's tool
// socket does not know it, nor any other assistant.memory.* method.
func TestMemoryUndoNotOnTheToolSocket(t *testing.T) {
	s := &Server{Member: "m1"}
	for _, method := range []string{protocol.MethodAssistantMemoryUndo, protocol.MethodAssistantMemoryEdit, protocol.MethodAssistantMemoryForget, protocol.MethodAssistantMemoryRead} {
		_, perr := s.dispatch(t.Context(), protocol.Request{Method: method, Params: json.RawMessage(`{"id":"mem-1","version":1}`)})
		if perr == nil || perr.Code != protocol.CodeMethodNotFound {
			t.Errorf("%s on the tool socket = %v, want method not found", method, perr)
		}
	}
	for _, method := range []string{protocol.MethodAssistantMyMemoryWrite, protocol.MethodAssistantMyMemoryRetire} {
		if !Reversible(method) {
			t.Errorf("%s is not reversible", method)
		}
	}
}
