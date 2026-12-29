package native

import (
	"os"
	"path"
	"reflect"
	"strings"
	"testing"
)

const (
	claudeID    = "0b2f6b8e-3c1d-4f5a-9e7b-1a2b3c4d5e6f"
	otherClaude = "1c9d7a3e-2b4f-4e6a-8d1c-0f9e8d7c6b5a"
	project     = ".claude/projects/-workspace/" + claudeID
	edit        = ".claude/file-history/" + claudeID + "/edit@v1"
	mainLog     = project + ".jsonl"
	childLog    = project + "/subagents/agent-abc.jsonl"
	turns       = `{"parentUuid":null,"isSidechain":false,"sessionId":"` + claudeID + `","cwd":"/workspace","uuid":"11111111-1111-4111-8111-111111111111","type":"user","message":{"role":"user","content":"Count lines"}}
{"parentUuid":"11111111-1111-4111-8111-111111111111","isSidechain":false,"sessionId":"` + claudeID + `","cwd":"/workspace","uuid":"22222222-2222-4222-8222-222222222222","type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Three lines."}]}}
`
)

func putClaude(t *testing.T, r *os.Root, name, data string) {
	t.Helper()
	if err := r.MkdirAll(path.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteFile(name, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestClaudeRoundTrip(t *testing.T) {
	src := home(t)
	child := strings.ReplaceAll(turns, "false", `true,"agentId":"abc"`)
	want := ClaudeHistory{mainLog: []byte(turns), childLog: []byte(child), edit: []byte("before\n")}
	for name, data := range want {
		putClaude(t, src, name, string(data))
		putClaude(t, src, strings.Replace(name, claudeID, otherClaude, 1), "unrelated")
	}
	putClaude(t, src, ".claude/projects/-workspace/memory/topic.md", "unrelated")
	h, err := CaptureClaude(src, claudeID, "/workspace")
	if err != nil || !reflect.DeepEqual(h, want) {
		t.Fatalf("capture mismatch: %v", err)
	}
	scope := Scope{Run: "run", Team: "team", Worker: "worker", ControllerRevision: 1, Attempt: 1, Generation: 1, Image: [32]byte{1}, Mode: "acp", ACPHistory: [32]byte{2}, Adapter: "claude", Schema: 1, NativeID: claudeID, CWD: "/workspace"}
	frozen, pin := checkFrozen(t, src, scope)
	digest := h.Digest()
	if err = os.RemoveAll(src.Name()); err != nil {
		t.Fatal(err)
	}
	target := home(t)
	if err = frozen.Restore(target, scope, pin); err != nil {
		t.Fatal(err)
	}
	if got, readErr := CaptureClaude(target, claudeID, scope.CWD); readErr != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("claude recapture", readErr)
	}
	dst := home(t)
	if h.RestoreClaude(dst, otherClaude, "/workspace", digest) == nil || h.RestoreClaude(dst, claudeID, "/other", digest) == nil {
		t.Fatal("accepted wrong binding")
	}
	if err = h.RestoreClaude(dst, claudeID, "/workspace", digest); err != nil {
		t.Fatal(err)
	}
	got, err := CaptureClaude(dst, claudeID, "/workspace")
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("restore mismatch: %v", err)
	}
	if h.RestoreClaude(dst, claudeID, "/workspace", digest) == nil {
		t.Fatal("overwrote history")
	}
	for _, name := range []string{childLog, edit} {
		saved := h[name]
		delete(h, name)
		if h.RestoreClaude(home(t), claudeID, "/workspace", digest) == nil {
			t.Fatal("accepted missing file")
		}
		h[name] = saved
	}
}
func TestClaudeVersionedRows(t *testing.T) {
	src := home(t)
	data := strings.ReplaceAll(turns, `"parentUuid":`, `"version":"2.1.358","parentUuid":`)
	putClaude(t, src, mainLog, data)
	h, err := CaptureClaude(src, claudeID, "/workspace")
	if err != nil || string(h[mainLog]) != data {
		t.Fatalf("versioned history: %v", err)
	}
	if _, _, err = claudePaths(claudeID, "/workspace/my_app"); err == nil {
		t.Fatal("unsupported project path")
	}
}

func TestClaudeIncomplete(t *testing.T) {
	for _, bad := range []string{
		strings.Replace(turns, `"sessionId":`, `"sessionId":"`+otherClaude+`","SessionID":`, 1),
		strings.Replace(turns, `"sessionId":`, `"sessionId":"`+otherClaude+`","sessionId":`, 1),
		strings.Replace(turns, `"sessionId":`, `"sessionid":`, 1),
		strings.Replace(turns, "{", `{"version":"unknown",`, 1), "", turns[:len(turns)-1], turns + "{\n", strings.Replace(turns, claudeID, otherClaude, 1), strings.Replace(turns, "/workspace", "/other", 1), strings.Replace(turns, "1111", "3333", 1), strings.Replace(turns, "assistant", "unknown", 1)} {
		r := home(t)
		putClaude(t, r, mainLog, bad)
		if _, err := CaptureClaude(r, claudeID, "/workspace"); err == nil {
			t.Fatal("accepted invalid history")
		}
	}
}
func TestClaudeSidecars(t *testing.T) {
	for _, name := range []string{project + "/state.db", childLog, edit + ".wal", project + "/subagents/agent-abc.meta.json"} {
		r := home(t)
		putClaude(t, r, mainLog, turns)
		putClaude(t, r, name, "{}\n")
		if _, err := CaptureClaude(r, claudeID, "/workspace"); err == nil {
			t.Fatal("accepted invalid sidecar")
		}
	}
	r := home(t)
	putClaude(t, r, mainLog, turns)
	if err := r.Symlink(".", project); err != nil {
		t.Fatal(err)
	}
	if _, err := CaptureClaude(r, claudeID, "/workspace"); err == nil {
		t.Fatal("accepted directory link")
	}
}
