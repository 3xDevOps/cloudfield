package server

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestServerWiresSetupWithCarryAnswers: assistant-carry-answers takes
// effect only where the Assistant checks the member's rules: with
// assistant-memory on, stored or not, or off after a rule was saved, when
// the question of what to check first is read-only. There the setup
// methods read the server's store and server.info lists the feature; set
// with assistant-memory off and nothing ever saved, the methods and
// server.info answer as with the option off, and server.info says why;
// there the level methods are refused and a level's grants pass nothing.
func TestServerWiresSetupWithCarryAnswers(t *testing.T) {
	for _, tc := range []struct{ on, memory, used bool }{{on: true, memory: true}, {on: true, used: true}, {on: true}, {memory: true}, {used: true}, {}} {
		root, err := os.MkdirTemp("", "cf-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(root) })
		ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Role: domain.RoleSuperAdmin}
		if tc.used {
			var before *Server
			before, err = New(t.Context(), Config{DataDir: root, Runtime: carryRuntime{}, StandardImage: "busybox:1.36", AssistantMemory: true})
			if err != nil {
				t.Fatal(err)
			}
			if err = before.db.CreateMember(t.Context(), ada); err != nil {
				t.Fatal(err)
			}
			if _, err = before.db.AddMemberRule(t.Context(), store.RuleWrite{Member: ada.ID, Words: "ask me before touching billing", Source: "settings",
				SaidAt: time.Now(), Actor: store.RuleActor{Via: "dashboard"}}); err != nil {
				t.Fatal(err)
			}
			_ = before.Close()
		}
		s, err := New(t.Context(), Config{DataDir: root, Runtime: carryRuntime{}, StandardImage: "busybox:1.36", AssistantCarryAnswers: tc.on, AssistantMemory: tc.memory})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		if !tc.used {
			if err = s.db.CreateMember(t.Context(), ada); err != nil {
				t.Fatal(err)
			}
		}
		live := tc.on && (tc.memory || tc.used)
		raw, perr := s.ssh.Local(ada.ID).Call(t.Context(), protocol.MethodServerInfo, nil)
		var info protocol.ServerInfoResult
		note := map[bool]string{true: protocol.CarryAnswersNoRules}[tc.on && !live]
		if perr != nil || json.Unmarshal(raw, &info) != nil || info.CarryAnswersNote != note || slices.Contains(info.Features, protocol.FeatureCarryAnswers) != live {
			t.Fatalf("server.info with %+v = %s, %v; want the feature %v and the note %q", tc, raw, perr, live, note)
		}
		if on := s.db.StepsOn(); slices.Equal(on, []int{1}) != live || !live && len(on) != 0 {
			t.Fatalf("steps on with %+v = %v; want step 1 only where carried answers take effect, else none, so a level's grant passes nothing", tc, on)
		}
		for _, method := range []string{protocol.MethodAssistantLevelGet, protocol.MethodAssistantLevelSet} {
			_, perr = s.ssh.Local(ada.ID).Call(t.Context(), method, json.RawMessage(`{"level":"ask_everything"}`))
			if off := perr != nil && perr.Message == method+": carrying is not switched on on this server (assistant-carry-answers)"; off == live {
				t.Fatalf("%s with %+v = %v; want the off refusal only where carried answers take no effect", method, tc, perr)
			}
		}
		raw, perr = s.ssh.Local(ada.ID).Call(t.Context(), protocol.MethodAssistantSetupGet, nil)
		if !live {
			if perr == nil || perr.Message != protocol.MethodAssistantSetupGet+": the setup questions are off on this server (assistant-carry-answers)" {
				t.Fatalf("setup get with %+v = %s, %v; want the off refusal", tc, raw, perr)
			}
			continue
		}
		var f protocol.SetupForm
		if perr != nil || json.Unmarshal(raw, &f) != nil || f.FormVersion == 0 || len(f.Questions) != 2 || f.Questions[1].ReadOnly == tc.memory {
			t.Fatalf("setup get with %+v = %s, %v; want the form with 2 questions, the second read-only only with memory off", tc, raw, perr)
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

// TestServerSetupNamesAnAgentWhoseSessionsStartOrdinary: with
// assistant-carry-answers on, setup lists the member's launch agent whose
// sessions cannot run as carried sessions, as their launches start them.
func TestServerSetupNamesAnAgentWhoseSessionsStartOrdinary(t *testing.T) {
	root, err := os.MkdirTemp("", "cf-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	s, err := New(t.Context(), Config{DataDir: root, Runtime: carryRuntime{}, StandardImage: "busybox:1.36", AssistantCarryAnswers: true, AssistantMemory: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Role: domain.RoleSuperAdmin}
	if err = s.db.CreateMember(t.Context(), ada); err != nil {
		t.Fatal(err)
	}
	if err = s.db.PutLaunchDefaults(t.Context(), ada.ID, store.LaunchDefaults{Agent: "copilot", Source: "member"}, 0); err != nil {
		t.Fatal(err)
	}
	raw, perr := s.ssh.Local(ada.ID).Call(t.Context(), protocol.MethodAssistantSetupGet, nil)
	var f protocol.SetupForm
	if perr != nil || json.Unmarshal(raw, &f) != nil || len(f.Ordinary) != 1 || f.Ordinary[0].Agent != "copilot" || f.Ordinary[0].Reason == "" {
		t.Fatalf("setup get = %s, %v; want Copilot listed as starting ordinary sessions, with its reason", raw, perr)
	}
}
