package memberhome

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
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

// Deleting a session's conversation removes the files its id names that were
// made since the session was, and nothing of another conversation.
func TestRemoveConversationRemovesOnlyItsFiles(t *testing.T) {
	const own, other = "0b2f6b8e-3c1d-4f5a-9e7b-1a2b3c4d5e6f", "1c9d7a3e-2b4f-4e6a-8d1c-0f9e8d7c6b5a"
	ownFiles := []string{
		".claude/projects/-workspace/" + own + ".jsonl",
		".claude/projects/-workspace/" + own + "/subagents/agent.jsonl",
		".claude/projects/-other/" + own + ".jsonl",
		".claude/file-history/" + own + "/edit@v1",
	}
	otherFiles := []string{
		".claude/projects/-workspace/" + other + ".jsonl",
		".claude/projects/-workspace/" + other + "/subagents/agent.jsonl",
		".claude/file-history/" + other + "/edit@v1",
	}
	memory := []string{".claude/projects/-workspace/memory/MEMORY.md", ".claude/projects/-other/memory/MEMORY.md"}
	m, err := New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	claude, _ := harness.Lookup("claude")
	for i, tc := range []struct {
		name    string
		id      string
		age     time.Duration
		files   []string
		symlink bool
		gone    []string
	}{
		{name: "its own conversation", id: own, age: -time.Minute, files: slices.Concat(ownFiles, otherFiles, memory), gone: ownFiles},
		{name: "an id the agent does not issue", id: "memory", age: -time.Minute, files: slices.Concat(memory, otherFiles)},
		{name: "a conversation older than the session", id: own, age: time.Minute, files: ownFiles},
		{name: "a conversation through a symlink", id: own, age: -time.Minute, files: []string{".ssh/" + own + ".jsonl"}, symlink: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			member := domain.MemberID(fmt.Sprintf("member%d", i))
			home, perr := m.Path(member)
			if perr != nil {
				t.Fatal(perr)
			}
			files := map[string]string{}
			for _, name := range tc.files {
				files[name] = name
			}
			writeHomeFiles(t, home, files)
			if tc.symlink {
				if err = os.MkdirAll(filepath.Join(home, ".claude/projects"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err = os.Symlink("../../.ssh", filepath.Join(home, ".claude/projects/-ssh")); err != nil {
					t.Fatal(err)
				}
			}
			if err = m.RemoveConversation(member, claude, tc.id, time.Now().Add(tc.age)); err != nil {
				t.Fatalf("RemoveConversation: %v", err)
			}
			for _, name := range tc.files {
				if slices.Contains(tc.gone, name) {
					wantNoHomeFile(t, home, name)
				} else {
					wantHomeFile(t, home, name, name)
				}
			}
			if slices.Contains(tc.gone, ownFiles[1]) {
				wantNoHomeFile(t, home, ".claude/projects/-workspace/"+own)
			}
		})
	}
	for _, id := range []string{"*", "5e6?", "[0-9]*", "", ".."} {
		if m.RemoveConversation("member0", claude, id, time.Time{}) == nil {
			t.Errorf("RemoveConversation(%q) removed what a pattern matches", id)
		}
	}
	if err = m.RemoveConversation("nobody", claude, own, time.Time{}); err != nil {
		t.Errorf("removing from a member with no home: %v", err)
	}
}

func TestNamedCodexConversationAndSetup(t *testing.T) {
	logins := newTestLogins(t)
	a := domain.Account{Member: "member", Login: "lgn-a"}
	const id = "00000000-0000-0000-0000-000000000001"
	const rollout = ".codex/sessions/2026/12/10/rollout-2026-12-10T10-00-00-" + id + ".jsonl"
	dir, err := logins.Add(a.Member, "codex", a.Login)
	if err != nil {
		t.Fatal(err)
	}
	other, err := logins.Add(a.Member, "codex", "lgn-b")
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFiles(t, dir, map[string]string{rollout: "a", codexCredentialPath: `{"OPENAI_API_KEY":"invented"}`})
	writeHomeFiles(t, other, map[string]string{rollout: "b"})
	identity, err := logins.Inspect(a.Member, "codex", a.Login)
	if err != nil {
		t.Fatal(err)
	}
	if err = logins.Settle(a.Member, "codex", a.Login, identity); err != nil {
		t.Fatal(err)
	}
	if err = CheckCodexSetup(dir); err != nil {
		t.Fatal(err)
	}
	profile, _ := harness.Lookup("codex")
	if err = logins.RemoveConversation(a, profile, id, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(dir, rollout)); !os.IsNotExist(err) {
		t.Fatal("selected history remained")
	}
	wantHomeFile(t, other, rollout, "b")
	writeHomeFiles(t, dir, map[string]string{".codex/config.toml": "cli_auth_credentials_store = 'keyring'"})
	if CheckCodexSetup(dir) == nil {
		t.Fatal("changed credential store")
	}
	writeHomeFiles(t, dir, map[string]string{".codex/config.toml": "cli_auth_credentials_store = 'file'", codexCredentialPath: `{"OPENAI_API_KEY":"changed"}`})
	if CheckCodexSetup(dir) == nil {
		t.Fatal("changed key")
	}
	if err = os.Remove(filepath.Join(dir, codexCredentialPath)); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink("../identity.json", filepath.Join(dir, codexCredentialPath)); err != nil {
		t.Fatal(err)
	}
	if _, err = logins.ReadCredential(a.Member, "codex", a.Login, 4096); err == nil {
		t.Fatal("read a linked login")
	}
}

func TestNamedCodexIdentityExactFields(t *testing.T) {
	for _, tc := range []struct {
		name, original, changed string
	}{
		{"key", `{"OPENAI_API_KEY":"first"}`, `{"OPENAI_API_KEY":"other","openai_api_key":"first"}`},
		{"account", `{"tokens":{"access_token":"a","refresh_token":"b","account_id":"first"}}`, `{"tokens":{"access_token":"a","refresh_token":"b","account_id":"other","ACCOUNT_ID":"first"}}`},
		{"tokens", `{"tokens":{"access_token":"a","refresh_token":"b","account_id":"first"}}`, `{"tokens":{"access_token":"a","refresh_token":"b","account_id":"other"},"Tokens":{"account_id":"first"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, err := CodexIdentity([]byte(tc.original))
			if err != nil {
				t.Fatal(err)
			}
			if after, err := CodexIdentity([]byte(tc.changed)); err == nil && after == before {
				t.Fatal("case variant masked a changed identity")
			}
		})
	}
	for _, data := range []string{
		`{"auth_mode":"apikey","openai_api_key":"fabricated"}`,
		`{"tokens":{"access_token":"a","refresh_token":"b","ACCOUNT_ID":"only"}}`,
		`{"tokens":{"Access_Token":"a","refresh_token":"b","account_id":"only"}}`,
	} {
		if _, err := CodexIdentity([]byte(data)); err == nil {
			t.Error("accepted an alias in place of a required field")
		}
	}
}
