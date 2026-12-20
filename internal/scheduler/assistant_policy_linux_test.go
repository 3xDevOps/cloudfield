package scheduler

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestAssistantPolicyIsReadableUnderAnyUmask writes the assistant's managed
// settings under umask 077, over a copy the server left unreadable: the
// container's user, who is not the server's, can still read them.
func TestAssistantPolicyIsReadableUnderAnyUmask(t *testing.T) {
	old := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(old) })
	root := t.TempDir()
	stale := assistantPolicyDir(root, "member", "/etc/claude-code")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "managed-settings.json"), assistantClaudeSettings, 0o600); err != nil {
		t.Fatal(err)
	}
	for p, files := range assistantPolicyPaths {
		dir := assistantPolicyDir(root, "member", p)
		if err := writeAssistantPolicy(dir, files); err != nil {
			t.Fatal(err)
		}
		wantMode(t, dir, 0o755)
		for name := range files {
			wantMode(t, filepath.Join(dir, name), 0o644)
		}
	}
}

func wantMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s has mode %v, want %v", path, got, want)
	}
}
