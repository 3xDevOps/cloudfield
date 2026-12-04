//go:build !windows

package selfupdate

import (
	"os"
	"path/filepath"
	"testing"
)

func installDir(t *testing.T) (dir, self string) {
	t.Helper()
	dir = t.TempDir()
	self = filepath.Join(dir, "aether")
	if err := os.WriteFile(self, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, self
}

func foreignCloudfield(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "cloudfield"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestCommandNameNeedsOurCloudfieldToRunFromTheShell(t *testing.T) {
	t.Run("link beside the binary, on PATH", func(t *testing.T) {
		dir, self := installDir(t)
		t.Setenv("PATH", dir)
		if err := Link(dir); err != nil {
			t.Fatal(err)
		}
		if got := CommandName(self); got != "cloudfield" {
			t.Fatalf("CommandName = %q, want cloudfield", got)
		}
	})
	t.Run("no link", func(t *testing.T) {
		dir, self := installDir(t)
		t.Setenv("PATH", dir)
		if got := CommandName(self); got != "aether" {
			t.Fatalf("CommandName = %q, want aether", got)
		}
	})
	t.Run("another program beside the binary", func(t *testing.T) {
		dir, self := installDir(t)
		t.Setenv("PATH", dir)
		foreignCloudfield(t, dir)
		if got := CommandName(self); got != "aether" {
			t.Fatalf("CommandName = %q, want aether", got)
		}
	})
	t.Run("only aether on PATH, through a symlink", func(t *testing.T) {
		dir, self := installDir(t)
		if err := Link(dir); err != nil {
			t.Fatal(err)
		}
		bin := t.TempDir()
		if err := os.Symlink(self, filepath.Join(bin, "aether")); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin)
		if got := CommandName(self); got != "aether" {
			t.Fatalf("CommandName = %q, want aether: no cloudfield runs from the shell", got)
		}
	})
	t.Run("link reached through a relative PATH entry", func(t *testing.T) {
		dir, self := installDir(t)
		if err := Link(dir); err != nil {
			t.Fatal(err)
		}
		legacy := t.TempDir()
		if err := os.WriteFile(filepath.Join(legacy, "aether"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Chdir(filepath.Dir(dir))
		t.Setenv("PATH", legacy+string(os.PathListSeparator)+filepath.Join(".", filepath.Base(dir)))
		if got := CommandName(self); got != "cloudfield" {
			t.Fatalf("CommandName = %q, want cloudfield: the shell runs the link, aether runs the legacy copy", got)
		}
	})
	t.Run("another program earlier on PATH", func(t *testing.T) {
		dir, self := installDir(t)
		if err := Link(dir); err != nil {
			t.Fatal(err)
		}
		other := t.TempDir()
		foreignCloudfield(t, other)
		t.Setenv("PATH", other+string(os.PathListSeparator)+dir)
		if got := CommandName(self); got != "aether" {
			t.Fatalf("CommandName = %q, want aether: cloudfield runs the other program", got)
		}
	})
}
