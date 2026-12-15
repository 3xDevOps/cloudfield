package sshd

import (
	"strings"
	"testing"

	profilesvc "github.com/3xDevOps/cloudfield/internal/profile"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const madeUpKey = "sk-made-up-000000000000000000000000"

func configEdit(t *testing.T, e *testEnv, agent, rel, old, next string) *protocol.Error {
	t.Helper()
	_, perr := envCard(t, e, e.member.ID, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentConfigWrite, Agent: agent, Path: rel,
		Edits: []protocol.DailyEdit{{Old: old, New: next}}})
	return perr
}

// TestEnvironmentCardNeverChangesASignInSetting: a config write, push or
// rollback that adds, removes or alters a setting an agent reads to choose
// or make a sign-in is refused before any card; another edit of the same
// file makes one.
func TestEnvironmentCardNeverChangesASignInSetting(t *testing.T) {
	t.Parallel()
	e, _, homes := newEnvironmentEnv(t)
	settings := "{\n  \"theme\": \"dark\",\n  \"env\": {\n    \"CLAUDE_CODE_USE_BEDROCK\": \"0\",\n    \"EDITOR\": \"vi\"\n  }\n}\n"
	configFile(t, homes, e.member.ID, "settings.json", settings)
	homeFile(t, homes, e.member.ID, ".codex/config.toml", "model = \"made-up-model\"\n")
	for _, c := range []struct{ agent, rel, old, next string }{
		{"claude", "settings.json", `"CLAUDE_CODE_USE_BEDROCK": "0"`, `"CLAUDE_CODE_USE_BEDROCK": "1"`},
		{"claude", "settings.json", `"EDITOR": "vi"`, `"EDITOR": "vi", "CLAUDE_CODE_USE_VERTEX": "1"`},
		{"claude", "settings.json", "\"CLAUDE_CODE_USE_BEDROCK\": \"0\",\n    ", ""},
		{"claude", "settings.json", `"theme": "dark",`, `"theme": "dark", "apiKeyHelper": "made-up-helper",`},
		{"claude", "settings.json", `"EDITOR": "vi"`, `"EDITOR": "vi", "ANTHROPIC_BASE_URL": "https://gateway.example.test"`},
		{"claude", "settings.json", `"EDITOR": "vi"`, `"EDITOR": "vi", "ANTHROPIC_FEDERATION_RULE_ID": "made-up-rule"`},
		{"claude", "settings.json", "\"env\": {", "\"env\": {\n    \"ANTHROPIC_AUTH_TOKEN\": \"made-up\","},
		{"codex", "config.toml", `model = "made-up-model"`, "model = \"made-up-model\"\nforced_login_method = \"api\""},
		{"codex", "config.toml", `model = "made-up-model"`, "model = \"made-up-model\"\nopenai_base_url = \"https://gateway.example.test\""},
		{"codex", "config.toml", `model = "made-up-model"`, "model = \"made-up-model\"\ncli_auth_credentials_store = \"keyring\""},
	} {
		if perr := configEdit(t, e, c.agent, c.rel, c.old, c.next); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("%s %s edit to %q = %+v, want refused", c.agent, c.rel, c.next, perr)
		}
	}
	refusedUnread(t, e, "codex", ".env")
	if perr := configEdit(t, e, "claude", "settings.json", `"theme": "dark"`, `"theme": "light"`); perr != nil {
		t.Fatalf("theme edit = %+v, want a card", perr)
	}
	if perr := configEdit(t, e, "codex", "config.toml", `"made-up-model"`, `"other-made-up-model"`); perr != nil {
		t.Fatalf("codex model edit = %+v, want a card", perr)
	}

	push := func(content string) *protocol.Error {
		_, perr := envCard(t, e, e.member.ID, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentProfilePush, Agent: "claude",
			Files: []protocol.DailyEnvironmentFile{{Path: "settings.json", Content: content}}})
		return perr
	}
	if perr := push(strings.Replace(settings, `"EDITOR"`, `"CLAUDE_CODE_USE_VERTEX": "1", "EDITOR"`, 1)); perr == nil || perr.Code != protocol.CodeDenied {
		t.Errorf("push adding a sign-in variable = %+v, want refused", perr)
	}
	if perr := push(strings.Replace(settings, "dark", "light", 1)); perr != nil {
		t.Errorf("push changing the theme = %+v, want a card", perr)
	}

	svc := e.srv.cfg.Profiles.(*profilesvc.Service)
	var ids []string
	for _, content := range []string{"{\"apiKeyHelper\": \"made-up-helper\"}\n", settings} {
		snap, err := svc.Stage(t.Context(), string(e.member.ID), "claude", []profilesvc.File{{Path: "settings.json", Mode: 0o644, Content: []byte(content)}})
		if err != nil {
			t.Fatal(err)
		}
		if err = svc.Publish(t.Context(), snap); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, string(snap.ID))
	}
	if _, perr := envCard(t, e, e.member.ID, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentProfileRollback, Agent: "claude", SnapshotID: ids[0]}); perr == nil || perr.Code != protocol.CodeDenied {
		t.Errorf("rollback to a snapshot with apiKeyHelper = %+v, want refused", perr)
	}

	configFile(t, homes, e.member.ID, "settings.json", "{\n  \"theme\": \"dark\",\n  \"env\": {\"ANTHROPIC_API_KEY\": \""+madeUpKey+"\"}\n}\n")
	if perr := configEdit(t, e, "claude", "settings.json", `"theme": "dark"`, `"theme": "light"`); perr == nil || strings.Contains(perr.Message, madeUpKey) {
		t.Errorf("edit beside a key = %+v, want refused without it", perr)
	}
}

// TestDailyEditRefusalsAreFixedSentences: an edit that cannot be shown or
// made answers one code and one sentence whatever the reason, so a refusal
// tells nothing of a file's content.
func TestDailyEditRefusalsAreFixedSentences(t *testing.T) {
	t.Parallel()
	e, _, homes := newEnvironmentEnv(t)
	configFile(t, homes, e.member.ID, "plain.txt", "aaa\nbbb\n")
	configFile(t, homes, e.member.ID, "notes.txt", "aaa\nkey = "+madeUpKey+"\n")
	configFile(t, homes, e.member.ID, "settings.json", "{\n  \"env\": {\"CLAUDE_CODE_USE_BEDROCK\": \"0\"}\n}\n")
	homeFile(t, homes, e.member.ID, ".claude/crlf.txt", "aaa\r\nbbb\r\n")
	homeFile(t, homes, e.member.ID, ".claude/blob.txt", "aaa\x00bbb\n")
	edit := func(rel, old, next string) *protocol.Error { return configEdit(t, e, "claude", rel, old, next) }
	reasons := []struct {
		name string
		perr *protocol.Error
	}{
		{"old text missing", edit("plain.txt", "zzz", "x")},
		{"old text found twice", edit("plain.txt", "b", "x")},
		{"no change", edit("plain.txt", "aaa", "aaa")},
		{"file over 1 MiB", edit("plain.txt", "aaa", strings.Repeat("x", protocol.DailyEditMaxFileBytes))},
		{"diff over a card", edit("plain.txt", "aaa", strings.Repeat("x\n", protocol.DailyEditMaxDiffLines))},
		{"CR line endings", edit("crlf.txt", "aaa", "ccc")},
		{"not text", edit("blob.txt", "aaa", "ccc")},
		{"secret beside the edit", edit("notes.txt", "aaa", "ccc")},
		{"right prefix of a key", edit("notes.txt", "key = sk-made-up-00", "kay = sk-made-up-00")},
		{"wrong prefix of a key", edit("notes.txt", "key = sk-made-up-01", "kay = sk-made-up-01")},
		{"sign-in setting", edit("settings.json", `"0"`, `"1"`)},
	}
	first := reasons[0]
	if first.perr == nil {
		t.Fatalf("%s = nil, want refused", first.name)
	}
	for _, r := range reasons {
		if r.perr == nil || r.perr.Code != first.perr.Code || r.perr.Message != first.perr.Message {
			t.Errorf("%s = %+v; %s = %+v; want the same code and sentence", r.name, r.perr, first.name, first.perr)
		}
	}
}
