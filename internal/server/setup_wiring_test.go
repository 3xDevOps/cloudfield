package server

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestServerWiresSetupWithCarryAnswers: with assistant-carry-answers on,
// the setup methods read the server's store, and ask what to check first
// only where the Assistant checks the member's rules; off, they answer
// that the setup questions are off, as before.
func TestServerWiresSetupWithCarryAnswers(t *testing.T) {
	for _, tc := range []struct {
		on, memory bool
		questions  int
	}{{on: true, memory: true, questions: 2}, {on: true, questions: 1}, {}} {
		root, err := os.MkdirTemp("", "cf-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(root) })
		s, err := New(t.Context(), Config{DataDir: root, Runtime: carryRuntime{}, StandardImage: "busybox:1.36", AssistantCarryAnswers: tc.on, AssistantMemory: tc.memory})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Role: domain.RoleSuperAdmin}
		if err = s.db.CreateMember(t.Context(), ada); err != nil {
			t.Fatal(err)
		}
		raw, perr := s.ssh.Local(ada.ID).Call(t.Context(), protocol.MethodAssistantSetupGet, nil)
		if !tc.on {
			if perr == nil || perr.Message != protocol.MethodAssistantSetupGet+": the setup questions are off on this server (assistant-carry-answers)" {
				t.Fatalf("setup get with carried answers off = %s, %v; want the off refusal", raw, perr)
			}
			continue
		}
		var f protocol.SetupForm
		if perr != nil || json.Unmarshal(raw, &f) != nil || f.FormVersion == 0 || len(f.Questions) != tc.questions {
			t.Fatalf("setup get with carried answers on, memory %v = %s, %v; want the form with %d questions", tc.memory, raw, perr, tc.questions)
		}
	}
}
