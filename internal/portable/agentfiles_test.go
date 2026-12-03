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
	got, _, err := Read(b)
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
	if _, _, err := Read([]byte(repeated)); err == nil || !strings.Contains(err.Error(), "repeats an earlier one") {
		t.Fatalf("Read of a repeated entry = %v", err)
	}
}
