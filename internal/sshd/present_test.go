package sshd

import (
	"context"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// Only the Assistant's tool socket serves assistant.present: no person
// client, connector or session reaches it on the control channel.
func TestPresentNotAControlMethod(t *testing.T) {
	t.Parallel()
	if _, ok := methodHandlers[protocol.MethodAssistantPresent]; ok {
		t.Fatal("the control channel serves assistant.present")
	}
	if _, ok := connectorMethodScopes[protocol.MethodAssistantPresent]; ok {
		t.Fatal("a connector scope admits assistant.present")
	}
	e := newTestEnv(t, nil)
	for name, l := range map[string]*Local{"person": e.srv.Local(e.member.ID), "assistant": e.srv.AssistantLocal(e.member.ID)} {
		if _, perr := l.Call(context.Background(), protocol.MethodAssistantPresent, []byte(`{"v":1}`)); perr == nil || perr.Code != protocol.CodeMethodNotFound {
			t.Errorf("%s: got %v, want method not found", name, perr)
		}
	}
}
