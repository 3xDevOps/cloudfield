package selfupdate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCommandNameTriesCfdThenCloudfieldOnWindows(t *testing.T) {
	t.Setenv("PATHEXT", ".EXE;.CMD")
	t.Run("both shims beside the binary, on PATH", func(t *testing.T) {
		dir := t.TempDir()
		writeBinaries(t, dir, "bin", "cloudfield.exe")
		if err := Link(dir); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		if got := CommandName(filepath.Join(dir, "cloudfield.exe")); got != "cfd" {
			t.Fatalf("CommandName = %q, want cfd", got)
		}
	})
	t.Run("another program at cfd.cmd", func(t *testing.T) {
		dir := t.TempDir()
		writeBinaries(t, dir, "bin", "cloudfield.exe")
		if err := os.WriteFile(filepath.Join(dir, "cfd.cmd"), []byte("@echo someone else's\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Link(dir); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		if got := CommandName(filepath.Join(dir, "cloudfield.exe")); got != "cloudfield" {
			t.Fatalf("CommandName = %q, want cloudfield", got)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "cfd.cmd")); string(got) != "@echo someone else's\r\n" {
			t.Fatalf("cfd.cmd was replaced: %q", got)
		}
	})
}
