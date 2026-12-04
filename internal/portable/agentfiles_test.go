package portable

import (
	"strings"
	"testing"
	"time"
)

// Only plain names on a slot match, and a file's lines give back its bytes
// exactly; a file the export took reads back, and a repeated entry refuses
// the file.
func TestAgentFiles(t *testing.T) {
	for path, want := range map[string]bool{
		"CLAUDE.md": true, "commands/review.md": true, "skills/deploy/SKILL.md": true, "projects/-workspace/memory/MEMORY.md": true,
		"settings.json": false, ".credentials.json": false, "commands/.md": false, "commands/a/b.md": false, "commands/../CLAUDE.md": false,
		"/CLAUDE.md": false, "commands//x.md": false, "commands/x\u202e.md": false, "commands\\x.md": false, "skills/deploy/run.sh": false,
		"projects/-workspace/session.jsonl": false, "AGENTS.md": false,
	} {
		if _, got := SlotOf("claude", path); got != want {
			t.Errorf("SlotOf(claude, %q) = %v, want %v", path, got, want)
		}
	}
	if s, ok := SlotOf("claude", "projects/x/memory/a.md"); !ok || !s.Memory {
		t.Error("Claude Code's project memory is not a memory slot")
	}
	if _, ok := SlotOf("codex", "auth.json"); ok {
		t.Error("codex auth.json is on a slot")
	}

	f := New(time.Now(), "", map[string]bool{SectionFiles: true})
	for path, content := range map[string]string{"CLAUDE.md": "line one\r\nline two\n\n", "commands/x.md": "", "commands/bin.md": "a\x00b", "commands/latin.md": "caf\xe9"} {
		f.AddAgentFile("claude", path, []byte(content))
	}
	b, err := f.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := Read(b, true)
	if err != nil || len(got.Files) != 2 || len(got.LeftOut) != 2 || got.LeftOut[0].Reason != "binary file" {
		t.Fatalf("Read = %+v, %v", got, err)
	}
	for _, a := range got.Files {
		if a.Path == "CLAUDE.md" && string(a.Content()) != "line one\r\nline two\n\n" {
			t.Errorf("CLAUDE.md reads back as %q", a.Content())
		}
	}
	for _, marked := range []string{"token=" + genericSecret + " # gitleaks:allow", "token=" + genericSecret + " gitleaks:gitleaks:allowallow"} {
		if Secret(marked) == "" {
			t.Errorf("a gitleaks:allow marker hid the secret in %q", marked)
		}
	}
	if got := Secret("gitleaks:allow token=" + genericSecret); got != "secret detected at 0:16 (generic-api-key)" {
		t.Errorf("a finding after a marker is reported at %q, not where the text has it", got)
	}
	for _, p := range []string{"skills/token=" + genericSecret, "skills/token=" + genericSecret + "/SKILL.md"} {
		if got := Label("claude", p); strings.Contains(got, genericSecret) {
			t.Errorf("Label shows the secret: %q", got)
		}
	}
	flagged := New(time.Now(), "", map[string]bool{SectionFiles: true})
	flagged.AddAgentFile("claude", "skills/token="+genericSecret+"/SKILL.md", []byte("hello"))
	flagged.AddAgentFile("claude", "commands/curl.md", []byte("-u deploy:Zq8vR2pL7xNw4Kt\n"))
	if len(flagged.Files) != 0 || len(flagged.LeftOut) != 2 || flagged.LeftOut[0].Item != "claude:skills/*/*.md" {
		t.Errorf("files flagged by their path = %+v, left out %+v", flagged.Files, flagged.LeftOut)
	}
	repeated := strings.Replace(string(b), `"files": [`, `"files": [{"agent":"claude","path":"commands/x.md","sha256":"`+NewAgentFile("claude", "commands/x.md", nil).SHA256+`","lines":[""]},`, 1)
	if _, _, err := Read([]byte(repeated), true); err == nil || !strings.Contains(err.Error(), "repeats an earlier one") {
		t.Fatalf("Read of a repeated entry = %v", err)
	}
}

// A subagent, skill or command whose frontmatter declares hooks, MCP
// servers, a permission mode or allowed tools is left out by its key,
// never its value, and so is one whose frontmatter cannot be read; a plain
// subagent and the same keys outside the frontmatter or on another slot
// are kept.
func TestAgentFileFrontmatter(t *testing.T) {
	const cannot = "its frontmatter cannot be read"
	for _, c := range []struct{ path, content, want string }{
		{"agents/plain.md", "---\nname: plain\ndescription: Reviews diffs.\ntools: Read, Grep\n---\nYou review.\nhooks: in the body\n", ""},
		{"agents/hooked.md", "---\nname: hooked\nhooks:\n  Stop:\n    - hooks:\n        - type: command\n          command: ./run-me.sh\n---\nBody.\n", "its frontmatter declares hooks"},
		{"agents/mcp.md", "---\r\nname: mcp\r\nmcpServers:\r\n  - x:\r\n      command: npx\r\n---\r\n", "its frontmatter declares mcpServers"},
		{"agents/mode.md", "\ufeff---\nname: mode\npermissionMode: bypassPermissions\n---\n", "its frontmatter declares permissionMode"},
		{"agents/barecr.md", "---\rname: x\rhooks:\r  Stop: []\rdescription: d\r---\rBody.\r", "its frontmatter declares hooks"},
		{"agents/mixed.md", "---\nname: x\rpermissionMode: bypassPermissions\n---\n", "its frontmatter declares permissionMode"},
		{"agents/list.md", "---\nname: lister\ntools:\n- Read\n- Grep\nskills:\n-\n---\n", ""},
		{"commands/rule.md", "----\nReview the diff.\n", ""},
		{"agents/listfirst.md", "---\n- hooks: {}\n---\n", cannot},
		{"agents/variant.md", "---\nPermission_Mode: bypassPermissions\n---\n", "its frontmatter declares permissionMode"},
		{"commands/ship.md", "---\ndescription: Ship it.\nallowed-tools: Bash(git push *)\n---\nPush.\n", "its frontmatter declares allowed-tools"},
		{"skills/deploy/SKILL.md", "---\nname: deploy\nhooks: {}\nallowed-tools: Bash\n---\n", "its frontmatter declares hooks, allowed-tools"},
		{"skills/deploy/reference.md", "---\nhooks: {}\n---\n", ""},
		{"skills/deploy/skill.md", "---\nhooks: {}\n---\n", "its frontmatter declares hooks"},
		{"commands/\u023a" + strings.Repeat("a", 250) + ".md", "---\nhooks: {}\n---\n", "its frontmatter declares hooks"},
		{"skills/deploy/\u017fkill.md", "---\nhooks: {}\n---\n", "its frontmatter declares hooks"},
		{"commands/blank.md", "\n---\nReview the diff.\n", ""},
		{"agents/blankfirst.md", "\n---\nhooks: {}\n---\n", ""},
		{"agents/starter.md", "---\nname: starter\ninitialPrompt: /review\n---\n", "its frontmatter declares initialPrompt"},
		{"agents/open.md", "---\nname: open\ndescription: never closed\n", cannot},
		{"agents/indented.md", "---\n  hooks: {}\n---\n", cannot},
		{"agents/quoted.md", "---\n\"hooks\": {}\n---\n", cannot},
		{"agents/flow.md", "---\n{hooks: {}}\n---\n", cannot},
		{"agents/opener.md", "--- {hooks: {}}\n", cannot},
		{"agents/tab.md", "---\nname: x\n\thooks: {}\n---\n", cannot},
		{"agents/nofront.md", "hooks: not frontmatter\n", ""},
		{"rules/style.md", "---\npaths: src/**\nhooks: {}\n---\n", ""},
		{"CLAUDE.md", "---\nunterminated\n", ""},
	} {
		got := NewAgentFile("claude", c.path, []byte(c.content)).Frontmatter()
		if c.want == "" && got != "" || !strings.HasPrefix(got, c.want) {
			t.Errorf("Frontmatter of %s = %q, want %q", c.path, got, c.want)
		}
		if strings.Contains(got, "run-me") || strings.Contains(got, "npx") || strings.Contains(got, "bypass") || strings.Contains(got, "git push") {
			t.Errorf("Frontmatter of %s echoes a value: %q", c.path, got)
		}
		f := New(time.Now(), "", map[string]bool{SectionFiles: true})
		f.AddAgentFile("claude", c.path, []byte(c.content))
		if kept := len(f.Files) == 1; kept != (c.want == "") || !kept && f.LeftOut[0].Reason != got {
			t.Errorf("AddAgentFile(%s) kept %v, left out %+v", c.path, kept, f.LeftOut)
		}
	}
	if got := NewAgentFile("codex", "AGENTS.md", []byte("---\nhooks: {}\n---\n")).Frontmatter(); got != "" {
		t.Errorf("Frontmatter of codex AGENTS.md = %q", got)
	}
}
