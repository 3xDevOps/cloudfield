package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTheAssistantDirectoryIsTheServersAlone(t *testing.T) {
	data := t.TempDir()
	assistant := filepath.Join(data, "assistant")
	if err := os.MkdirAll(filepath.Join(assistant, "m1", "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{data, assistant} {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s, err := New(t.Context(), Config{DataDir: data, Runtime: workspaceDeletionRuntime{}, StandardImage: "busybox:1.36"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	info, err := os.Stat(assistant)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("the Assistant's directory is %v, want only the server's user to reach it", info.Mode().Perm())
	}
}

func TestTheServerRepairsAnAssistantDirectoryItCannotRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any directory")
	}
	dir := filepath.Join(t.TempDir(), "assistant")
	if err := os.Mkdir(dir, 0o300); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o300); err != nil {
		t.Fatal(err)
	}
	if err := keepAssistantDir(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("the Assistant's directory is %v, want 0700", info.Mode().Perm())
	}
}

func TestTheServerRefusesAnAssistantDirectoryItDoesNotOwn(t *testing.T) {
	t.Run("symlink", func(t *testing.T) {
		data, target := t.TempDir(), t.TempDir()
		if err := os.Chmod(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(data, "assistant")); err != nil {
			t.Fatal(err)
		}
		s, err := New(t.Context(), Config{DataDir: data, Runtime: workspaceDeletionRuntime{}, StandardImage: "busybox:1.36"})
		if err == nil {
			_ = s.Close()
			t.Fatal("the server started with a symlink for the Assistant's directory")
		}
		if info, statErr := os.Stat(target); statErr != nil || info.Mode().Perm() != 0o755 {
			t.Fatalf("the symlink's target = %v, %v; want it unchanged at 0755", info, statErr)
		}
	})
	t.Run("foreign owner", func(t *testing.T) {
		if os.Geteuid() != 0 {
			t.Skip("chown to another user needs root")
		}
		data := t.TempDir()
		assistant := filepath.Join(data, "assistant")
		if err := os.Mkdir(assistant, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(assistant, 65534, 65534); err != nil {
			t.Fatal(err)
		}
		s, err := New(t.Context(), Config{DataDir: data, Runtime: workspaceDeletionRuntime{}, StandardImage: "busybox:1.36"})
		if err == nil {
			_ = s.Close()
			t.Fatal("the server started with an Assistant directory another user owns")
		}
		if info, statErr := os.Stat(assistant); statErr != nil || info.Mode().Perm() != 0o755 {
			t.Fatalf("the foreign directory = %v, %v; want it unchanged at 0755", info, statErr)
		}
	})
}
