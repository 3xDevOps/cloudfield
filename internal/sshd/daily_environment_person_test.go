package sshd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestAssistantNeverWritesAnAgentsHomeFiles: the Assistant writes no
// agent's config file, config snapshot or definition, even on a card. Each
// such call is refused at the card and at the run in one sentence, and
// nothing changes.
func TestAssistantNeverWritesAnAgentsHomeFiles(t *testing.T) {
	t.Parallel()
	e, _, homes := newEnvironmentEnv(t)
	configFile(t, homes, e.member.ID, "settings.json", "{\"theme\":\"dark\"}\n")
	var first *protocol.Error
	same := func(what string, perr *protocol.Error) {
		t.Helper()
		if first == nil {
			first = perr
		}
		if perr == nil || perr.Code != protocol.CodeDenied || perr.Message != first.Message || !strings.Contains(perr.Message, "only you") {
			t.Errorf("%s = %+v, want refused as only yours: %+v", what, perr, first)
		}
	}
	for _, call := range []map[string]any{
		{"action": "config_write", "agent": "claude", "path": "settings.json", "edits": []any{map[string]any{"old": "dark", "new": "light"}}},
		{"action": "profile_push", "agent": "claude", "files": []any{map[string]any{"path": "settings.json", "content": "{}\n"}}},
		{"action": "profile_rollback", "agent": "claude", "snapshot_id": "snap-made-up"},
		{"action": "agent_register", "definition": map[string]any{"name": "mine", "executable": "mine", "tui_args": []any{"mine"}, "headless_args": []any{"mine"}}},
	} {
		_, perr := envCard(t, e, e.member.ID, call)
		same(call["action"].(string)+" card", perr)
		raw, err := json.Marshal(call)
		if err != nil {
			t.Fatal(err)
		}
		_, perr = runEnvCard(t, e, e.member.ID, protocol.DailyEnvironmentCardResult{Params: raw})
		same(call["action"].(string)+" run", perr)
	}
	if got := configContent(t, homes, e.member.ID); got != "{\"theme\":\"dark\"}\n" {
		t.Errorf("settings.json = %q", got)
	}
	if _, err := e.db.GetHarnessDefinition(t.Context(), e.member.ID, "mine"); err == nil {
		t.Error("mine was defined")
	}
}
