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
	self = filepath.Join(dir, "cloudfield")
	if err := os.WriteFile(self, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, self
}

func TestCommandNameTriesCfdThenCloudfield(t *testing.T) {
	t.Run("cfd beside the binary, on PATH", func(t *testing.T) {
		dir, self := installDir(t)
		t.Setenv("PATH", dir)
		if err := Link(dir); err != nil {
			t.Fatal(err)
		}
		if got := CommandName(self); got != "cfd" {
			t.Fatalf("CommandName = %q, want cfd", got)
		}
	})
	t.Run("another cfd earlier on PATH", func(t *testing.T) {
		dir, self := installDir(t)
		if err := Link(dir); err != nil {
			t.Fatal(err)
		}
		other := t.TempDir()
		if err := os.WriteFile(filepath.Join(other, "cfd"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", other+string(os.PathListSeparator)+dir)
		if got := CommandName(self); got != "cloudfield" {
			t.Fatalf("CommandName = %q, want cloudfield: cfd runs the other program", got)
		}
	})
	t.Run("no cfd", func(t *testing.T) {
		dir, self := installDir(t)
		t.Setenv("PATH", dir)
		if got := CommandName(self); got != "cloudfield" {
			t.Fatalf("CommandName = %q, want cloudfield", got)
		}
	})
	t.Run("another program at cfd beside the binary", func(t *testing.T) {
		dir, self := installDir(t)
		if err := os.WriteFile(filepath.Join(dir, "cfd"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		if got := CommandName(self); got != "cloudfield" {
			t.Fatalf("CommandName = %q, want cloudfield", got)
		}
	})
	t.Run("a cfd linked to another file", func(t *testing.T) {
		dir, self := installDir(t)
		if err := os.WriteFile(filepath.Join(dir, "other"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("other", filepath.Join(dir, "cfd")); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		if got := CommandName(self); got != "cloudfield" {
			t.Fatalf("CommandName = %q, want cloudfield", got)
		}
	})
}

func TestServerCommandNameTriesCfdServerThenCloudfieldServer(t *testing.T) {
	server := func(t *testing.T) (dir, self string) {
		t.Helper()
		dir = t.TempDir()
		self = filepath.Join(dir, "cloudfield-server")
		if err := os.WriteFile(self, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return dir, self
	}
	t.Run("linked, on PATH", func(t *testing.T) {
		dir, self := server(t)
		if err := Link(dir); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		if got := ServerCommandName(self); got != "cfd-server" {
			t.Fatalf("ServerCommandName = %q, want cfd-server", got)
		}
	})
	t.Run("another cfd-server earlier on PATH", func(t *testing.T) {
		dir, self := server(t)
		if err := Link(dir); err != nil {
			t.Fatal(err)
		}
		other := t.TempDir()
		if err := os.WriteFile(filepath.Join(other, "cfd-server"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", other+string(os.PathListSeparator)+dir)
		if got := ServerCommandName(self); got != "cloudfield-server" {
			t.Fatalf("ServerCommandName = %q, want cloudfield-server: cfd-server runs the other program", got)
		}
	})
	t.Run("no links", func(t *testing.T) {
		dir, self := server(t)
		t.Setenv("PATH", dir)
		if got := ServerCommandName(self); got != "cloudfield-server" {
			t.Fatalf("ServerCommandName = %q, want cloudfield-server", got)
		}
	})
}

func TestCommandNameChecksPath(t *testing.T) {
	t.Run("only cloudfield on PATH, through a symlink", func(t *testing.T) {
		dir, self := installDir(t)
		if err := Link(dir); err != nil {
			t.Fatal(err)
		}
		bin := t.TempDir()
		if err := os.Symlink(self, filepath.Join(bin, "cloudfield")); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin)
		if got := CommandName(self); got != "cloudfield" {
			t.Fatalf("CommandName = %q, want cloudfield: no cfd runs from the shell", got)
		}
	})
	t.Run("link reached through a relative PATH entry", func(t *testing.T) {
		dir, self := installDir(t)
		if err := Link(dir); err != nil {
			t.Fatal(err)
		}
		t.Chdir(filepath.Dir(dir))
		t.Setenv("PATH", filepath.Base(dir))
		if got := CommandName(self); got != "cfd" {
			t.Fatalf("CommandName = %q, want cfd", got)
		}
	})
}
