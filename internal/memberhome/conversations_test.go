package memberhome

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
)

func writeHomeFiles(t *testing.T, home string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func wantHomeFile(t *testing.T, home, name, body string) {
	t.Helper()
	if got, err := os.ReadFile(filepath.Join(home, name)); err != nil || string(got) != body {
		t.Errorf("%s = %q, %v; want %q", name, got, err, body)
	}
}

func wantNoHomeFile(t *testing.T, home, name string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(home, name)); !os.IsNotExist(err) {
		t.Errorf("%s: %v, want it absent", name, err)
	}
}

// A merge's copy adds the absorbed member's conversations beside the
// survivor's, replaces none, copies or follows no symlink, and its undo takes
// back only what it added.
func TestCarryConversationsAddsWithoutReplacingAndUndoes(t *testing.T) {
	m, err := New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	from, err := m.Path("absorbed")
	if err != nil {
		t.Fatal(err)
	}
	to, err := m.Path("survivor")
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFiles(t, from, map[string]string{
		".claude/projects/-workspace/a.jsonl":                 "absorbed a",
		".claude/projects/-workspace/b.jsonl":                 "absorbed b",
		".claude/projects/-workspace/a/subagents/agent.jsonl": "absorbed subagent",
		".codex/sessions/2026/12/10/rollout.jsonl":            "absorbed rollout",
		".ssh/id_ed25519":                                     "absorbed key",
	})
	if err = os.Chmod(filepath.Join(from, ".claude/projects/-workspace/a.jsonl"), 0o640); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err = os.Chtimes(filepath.Join(from, ".claude/projects/-workspace/a.jsonl"), old, old); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		".claude/projects/-workspace/key.jsonl": "../../../.ssh/id_ed25519",
		".claude/projects/-ssh":                 "../../.ssh",
		".codex/archived_sessions":              "../.ssh",
	} {
		if err = os.Symlink(target, filepath.Join(from, link)); err != nil {
			t.Fatal(err)
		}
	}
	writeHomeFiles(t, to, map[string]string{
		".claude/projects/-workspace/b.jsonl": "survivor b",
		".claude/settings.json":               "{}",
	})

	undo, err := m.CarryConversations("absorbed", "survivor", []string{".claude/projects", ".codex/sessions", ".codex/archived_sessions", ".pi/agent/sessions"})
	if err != nil {
		t.Fatalf("CarryConversations: %v", err)
	}
	wantHomeFile(t, to, ".claude/projects/-workspace/a.jsonl", "absorbed a")
	wantHomeFile(t, to, ".claude/projects/-workspace/b.jsonl", "survivor b")
	wantHomeFile(t, to, ".claude/projects/-workspace/a/subagents/agent.jsonl", "absorbed subagent")
	wantHomeFile(t, to, ".codex/sessions/2026/12/10/rollout.jsonl", "absorbed rollout")
	for _, name := range []string{".claude/projects/-workspace/key.jsonl", ".claude/projects/-ssh", ".codex/archived_sessions", ".ssh", ".pi"} {
		wantNoHomeFile(t, to, name)
	}
	info, err := os.Stat(filepath.Join(to, ".claude/projects/-workspace/a.jsonl"))
	if err != nil || info.Mode().Perm() != 0o640 || !info.ModTime().Equal(old) {
		t.Errorf("carried a.jsonl = %v, %v; want mode 0640 and the source's time", info, err)
	}

	writeHomeFiles(t, to, map[string]string{".codex/sessions/2026/12/11/rollout.jsonl": "survivor's new rollout"})
	if err = undo(); err != nil {
		t.Fatalf("undo: %v", err)
	}
	for _, name := range []string{".claude/projects/-workspace/a.jsonl", ".claude/projects/-workspace/a", ".codex/sessions/2026/12/10"} {
		wantNoHomeFile(t, to, name)
	}
	wantHomeFile(t, to, ".claude/projects/-workspace/b.jsonl", "survivor b")
	wantHomeFile(t, to, ".claude/settings.json", "{}")
	wantHomeFile(t, to, ".codex/sessions/2026/12/11/rollout.jsonl", "survivor's new rollout")
	wantHomeFile(t, from, ".claude/projects/-workspace/a.jsonl", "absorbed a")

	undo, err = m.CarryConversations("nobody", "survivor", []string{".claude/projects"})
	if err != nil || undo() != nil {
		t.Fatalf("carrying from a member with no home: %v", err)
	}
}

// Deleting a session's conversation removes the files its id names and
// nothing of another conversation, and refuses an id that is a pattern.
func TestRemoveConversationRemovesOnlyItsFiles(t *testing.T) {
	m, err := New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	home, err := m.Path("member")
	if err != nil {
		t.Fatal(err)
	}
	const gone, kept = "0b2f6b8e-3c1d-4f5a-9e7b-1a2b3c4d5e6f", "5e6f"
	writeHomeFiles(t, home, map[string]string{
		".claude/projects/-workspace/" + gone + ".jsonl":                 "gone",
		".claude/projects/-workspace/" + gone + "/subagents/agent.jsonl": "gone",
		".claude/projects/-other/" + gone + ".jsonl":                     "gone",
		".claude/file-history/" + gone + "/edit@v1":                      "gone",
		".claude/projects/-workspace/" + kept + ".jsonl":                 "kept",
		".claude/projects/-workspace/" + kept + "/subagents/agent.jsonl": "kept",
		".claude/file-history/" + kept + "/edit@v1":                      "kept",
		".claude/projects/-workspace/memory/MEMORY.md":                   "kept",
		".ssh/" + gone + ".jsonl":                                        "kept",
	})
	if err = os.Symlink("../../.ssh", filepath.Join(home, ".claude/projects/-ssh")); err != nil {
		t.Fatal(err)
	}
	claude, _ := harness.Lookup("claude")
	remove := func(member domain.MemberID, id string) error {
		return m.RemoveConversation(member, claude.ConversationFiles, harness.SessionPlaceholder, id)
	}
	for _, id := range []string{"*", "5e6?", "[0-9]*", "", ".."} {
		if remove("member", id) == nil {
			t.Errorf("RemoveConversation(%q) removed what a pattern matches", id)
		}
	}
	if err = remove("member", gone); err != nil {
		t.Fatalf("RemoveConversation: %v", err)
	}
	for _, name := range []string{".claude/projects/-workspace/" + gone + ".jsonl", ".claude/projects/-workspace/" + gone, ".claude/projects/-other/" + gone + ".jsonl", ".claude/file-history/" + gone} {
		wantNoHomeFile(t, home, name)
	}
	for _, name := range []string{".claude/projects/-workspace/" + kept + ".jsonl", ".claude/projects/-workspace/" + kept + "/subagents/agent.jsonl", ".claude/file-history/" + kept + "/edit@v1", ".claude/projects/-workspace/memory/MEMORY.md", ".ssh/" + gone + ".jsonl"} {
		wantHomeFile(t, home, name, "kept")
	}
	if err = remove("member", gone); err != nil {
		t.Errorf("removing a conversation again: %v", err)
	}
	if err = remove("nobody", gone); err != nil {
		t.Errorf("removing from a member with no home: %v", err)
	}
}
