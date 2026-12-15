package server

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestServerWiresSetupWithCarryAnswers: with assistant-carry-answers on,
// the setup methods read the server's store; off, they answer that the
// setup questions are off, as before.
func TestServerWiresSetupWithCarryAnswers(t *testing.T) {
	for _, on := range []bool{true, false} {
		root, err := os.MkdirTemp("", "cf-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(root) })
		s, err := New(t.Context(), Config{DataDir: root, Runtime: carryRuntime{}, StandardImage: "busybox:1.36", AssistantCarryAnswers: on})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Role: domain.RoleSuperAdmin}
		if err = s.db.CreateMember(t.Context(), ada); err != nil {
			t.Fatal(err)
		}
		raw, perr := s.ssh.Local(ada.ID).Call(t.Context(), protocol.MethodAssistantSetupGet, nil)
		if !on {
			if perr == nil || perr.Message != protocol.MethodAssistantSetupGet+": the setup questions are off on this server (assistant-carry-answers)" {
				t.Fatalf("setup get with carried answers off = %s, %v; want the off refusal", raw, perr)
			}
			continue
		}
		var f protocol.SetupForm
		if perr != nil || json.Unmarshal(raw, &f) != nil || f.FormVersion == 0 || len(f.Questions) == 0 {
			t.Fatalf("setup get with carried answers on = %s, %v; want the form", raw, perr)
		}
	}
}
