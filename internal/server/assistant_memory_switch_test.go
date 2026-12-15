package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/assistant"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func memoryServer(t *testing.T, root string, on bool) *Server {
	t.Helper()
	s, err := New(t.Context(), Config{DataDir: root, Runtime: workspaceDeletionRuntime{}, StandardImage: "busybox:1.36", AssistantMemory: on})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func memoryMember(t *testing.T, s *Server, name string) domain.MemberID {
	t.Helper()
	m := &domain.Member{DisplayName: name, TailnetLogin: strings.ToLower(name) + "@example.test", Role: domain.RoleCollaborator}
	if err := s.db.CreateMember(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	return m.ID
}

func memoryCall(t *testing.T, s *Server, member domain.MemberID, method string, params, out any) *protocol.Error {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	res, perr := s.ssh.Local(member).Call(t.Context(), method, raw)
	if perr == nil && out != nil {
		if err = json.Unmarshal(res, out); err != nil {
			t.Fatal(err)
		}
	}
	return perr
}

func memoryFeatures(t *testing.T, s *Server, member domain.MemberID) []string {
	t.Helper()
	var info protocol.ServerInfoResult
	if perr := memoryCall(t, s, member, protocol.MethodServerInfo, struct{}{}, &info); perr != nil {
		t.Fatal(perr)
	}
	return info.Features
}

func instructionFile(t *testing.T, root string, member domain.MemberID, name string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(scheduler.AssistantInstructionsDir(filepath.Join(root, "assistant"), member), name))
	if errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b), true
}

const (
	enforcedWords = "ask me before you message any session"
	judgedWords   = "keep every summary under five lines"
)

func saveRules(t *testing.T, s *Server, member domain.MemberID) {
	t.Helper()
	now := time.Now().UTC()
	for _, w := range []store.RuleWrite{
		{Member: member, Words: enforcedWords, Source: "message", SaidAt: now, Predicate: json.RawMessage(`{"capability":"act.message"}`),
			Actor: store.RuleActor{Via: "dashboard"}},
		{Member: member, Words: judgedWords, Source: "message", SaidAt: now, Actor: store.RuleActor{Via: "dashboard"}},
	} {
		if _, err := s.db.AddMemberRule(t.Context(), w); err != nil {
			t.Fatal(err)
		}
	}
}

// Switched on, rules saved, switched off: the rules part of MEMORY.md is
// still written and loaded, the dashboard is told to keep the Rules page,
// and the Rules page reads the member's rules.
func TestOffKeepsRules(t *testing.T) {
	root := t.TempDir()
	s := memoryServer(t, root, true)
	ada := memoryMember(t, s, "Ada")
	saveRules(t, s, ada)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = memoryServer(t, root, false)
	t.Cleanup(func() { _ = s.Close() })
	if err := s.assistant.RewriteMemoryFiles(t.Context(), ada); err != nil {
		t.Fatal(err)
	}
	text, ok := instructionFile(t, root, ada, "MEMORY.md")
	if !ok || !strings.Contains(text, judgedWords) || !strings.Contains(text, enforcedWords) ||
		!strings.Contains(text, "Rules saved earlier still apply; the index and the memory tools are switched off on this server.") {
		t.Fatalf("MEMORY.md after the switch went off (written %t):\n%s", ok, text)
	}
	if agents, _ := instructionFile(t, root, ada, "AGENTS.md"); !strings.Contains(agents, judgedWords) {
		t.Fatal("AGENTS.md does not carry the rules")
	}
	if f := memoryFeatures(t, s, ada); !slices.Contains(f, protocol.FeatureAssistantRules) || slices.Contains(f, protocol.FeatureAssistantMemory) {
		t.Fatalf("features = %v; want assistant-rules and not assistant-memory", f)
	}
	var list protocol.RulesListResult
	if perr := memoryCall(t, s, ada, protocol.MethodMemberRulesList, protocol.RulesListParams{}, &list); perr != nil || len(list.Rules) != 2 {
		t.Fatalf("rules.list while off = %+v, %v; want both rules", list.Rules, perr)
	}
	bob := memoryMember(t, s, "Bob")
	if f := memoryFeatures(t, s, bob); slices.Contains(f, protocol.FeatureAssistantRules) {
		t.Fatalf("a member with no rules is told of the Rules page: %v", f)
	}
}

// With the member's memory off and in a temporary chat, with the switch on
// and after it went off, MEMORY.md still loads the judged rule.
func TestJudgedRulesLoadWithMemoryOff(t *testing.T) {
	root := t.TempDir()
	s := memoryServer(t, root, true)
	ada := memoryMember(t, s, "Ada")
	saveRules(t, s, ada)
	off := false
	if perr := memoryCall(t, s, ada, protocol.MethodAssistantSettings, protocol.AssistantSettingsParams{PreferencesEnabled: &off}, nil); perr != nil {
		t.Fatal(perr)
	}
	check := func(when string) {
		t.Helper()
		dir := scheduler.AssistantInstructionsDir(filepath.Join(root, "assistant"), ada)
		if err := os.Remove(filepath.Join(dir, "MEMORY.md")); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if err := s.assistant.RewriteMemoryFiles(t.Context(), ada); err != nil {
			t.Fatal(err)
		}
		if text, _ := instructionFile(t, root, ada, "MEMORY.md"); !strings.Contains(text, judgedWords) {
			t.Fatalf("%s: MEMORY.md lacks the judged rule:\n%s", when, text)
		}
	}
	check("memory off")
	on := true
	if perr := memoryCall(t, s, ada, protocol.MethodAssistantSettings, protocol.AssistantSettingsParams{PreferencesEnabled: &on, Temporary: &on}, nil); perr != nil {
		t.Fatal(perr)
	}
	check("temporary chat")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = memoryServer(t, root, false)
	t.Cleanup(func() { _ = s.Close() })
	if perr := memoryCall(t, s, ada, protocol.MethodAssistantSettings, protocol.AssistantSettingsParams{PreferencesEnabled: &off}, nil); perr != nil {
		t.Fatal(perr)
	}
	check("switch off, memory off")
}

// On a server where -assistant-memory was never on, the instruction files
// are today's, no MEMORY.md is written, the dashboard is told of neither
// memory nor rules, a saved preference stays in member_preferences, and no
// row reaches M's tables.
func TestSwitchNeverOnWritesNoMemoryRow(t *testing.T) {
	root := t.TempDir()
	s := memoryServer(t, root, false)
	ada := memoryMember(t, s, "Ada")
	if perr := memoryCall(t, s, ada, protocol.MethodPreferenceAdd, protocol.PreferenceAddParams{Text: "Prefer table output in reports"}, nil); perr != nil {
		t.Fatal(perr)
	}
	if err := s.assistant.RewriteMemoryFiles(t.Context(), ada); err != nil {
		t.Fatal(err)
	}
	if _, ok := instructionFile(t, root, ada, "MEMORY.md"); ok {
		t.Fatal("MEMORY.md written on a server where the switch was never on")
	}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if text, _ := instructionFile(t, root, ada, name); text != assistant.Instructions {
			t.Fatalf("%s is not today's instructions", name)
		}
	}
	if f := memoryFeatures(t, s, ada); slices.Contains(f, protocol.FeatureAssistantRules) || slices.Contains(f, protocol.FeatureAssistantMemory) {
		t.Fatalf("features = %v", f)
	}
	perr := memoryCall(t, s, ada, protocol.MethodMemberRulesList, protocol.RulesListParams{}, nil)
	if perr == nil || !strings.HasSuffix(perr.Message, "the Assistant's memory is not switched on on this server") {
		t.Fatalf("rules.list = %v; want the off text", perr)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", "file:"+StorePath(root))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	for _, table := range []string{"assistant_memory", "assistant_memory_versions", "assistant_memory_purges", "member_rules",
		"member_rule_events", "present_requests"} {
		var n int
		if err = raw.QueryRowContext(context.Background(), "SELECT count(*) FROM "+table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s holds %d rows, %v; want none", table, n, err)
		}
	}
	var prefs int
	if err = raw.QueryRow(`SELECT count(*) FROM member_preferences`).Scan(&prefs); err != nil || prefs != 1 {
		t.Fatalf("member_preferences holds %d rows, %v; want the one saved", prefs, err)
	}
}
