package server

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// TestServerWiresSetupWithCarryAnswers: assistant-carry-answers takes
// effect only where the Assistant checks the member's rules. There the
// setup methods read the server's store and server.info lists the
// feature; set where assistant-memory has never been on, the methods and
// server.info answer as with the option off, and server.info says why.
func TestServerWiresSetupWithCarryAnswers(t *testing.T) {
	for _, tc := range []struct{ on, memory bool }{{on: true, memory: true}, {on: true}, {memory: true}, {}} {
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
		live := tc.on && tc.memory
		raw, perr := s.ssh.Local(ada.ID).Call(t.Context(), protocol.MethodServerInfo, nil)
		var info protocol.ServerInfoResult
		note := map[bool]string{true: protocol.CarryAnswersNoRules}[tc.on && !tc.memory]
		if perr != nil || json.Unmarshal(raw, &info) != nil || info.CarryAnswersNote != note || slices.Contains(info.Features, protocol.FeatureCarryAnswers) != live {
			t.Fatalf("server.info with carried answers %v, memory %v = %s, %v; want the feature %v and the note %q", tc.on, tc.memory, raw, perr, live, note)
		}
		raw, perr = s.ssh.Local(ada.ID).Call(t.Context(), protocol.MethodAssistantSetupGet, nil)
		if !live {
			if perr == nil || perr.Message != protocol.MethodAssistantSetupGet+": the setup questions are off on this server (assistant-carry-answers)" {
				t.Fatalf("setup get with carried answers %v, memory %v = %s, %v; want the off refusal", tc.on, tc.memory, raw, perr)
			}
			continue
		}
		var f protocol.SetupForm
		if perr != nil || json.Unmarshal(raw, &f) != nil || f.FormVersion == 0 || len(f.Questions) != 2 {
			t.Fatalf("setup get with carried answers and memory on = %s, %v; want the form with 2 questions", raw, perr)
		}
	}
}

// TestServerSetupRulesReadOnlyAfterMemoryOff: a restart with
// assistant-memory off after rules were saved keeps the question of what
// to check first, shown as it is, since the server takes no new rules.
func TestServerSetupRulesReadOnlyAfterMemoryOff(t *testing.T) {
	root, err := os.MkdirTemp("", "cf-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Role: domain.RoleSuperAdmin}
	for _, memory := range []bool{true, false} {
		s, err := New(t.Context(), Config{DataDir: root, Runtime: carryRuntime{}, StandardImage: "busybox:1.36", AssistantCarryAnswers: true, AssistantMemory: memory})
		if err != nil {
			t.Fatal(err)
		}
		if memory {
			if err = s.db.CreateMember(t.Context(), ada); err != nil {
				t.Fatal(err)
			}
			if _, err = s.db.AddMemberRule(t.Context(), store.RuleWrite{Member: ada.ID, Words: "ask me before touching billing", Source: "settings",
				SaidAt: time.Now(), Actor: store.RuleActor{Via: "dashboard"}}); err != nil {
				t.Fatal(err)
			}
		}
		raw, perr := s.ssh.Local(ada.ID).Call(t.Context(), protocol.MethodAssistantSetupGet, nil)
		_ = s.Close()
		var f protocol.SetupForm
		if perr != nil || json.Unmarshal(raw, &f) != nil || len(f.Questions) != 2 || f.Questions[1].ReadOnly == memory {
			t.Fatalf("setup get with memory %v = %s, %v; want the question of what to check first, read-only only with memory off", memory, raw, perr)
		}
	}
}
