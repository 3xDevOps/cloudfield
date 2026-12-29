package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
)

func pathToThisBinary(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a per-user Windows install has no symlinks")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err = os.Symlink(exe, filepath.Join(dir, "cloudfield")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return dir
}

// A saved command never names cfd, even where it is the only name on PATH
// that runs this binary: what reads the saved value knows only cloudfield.
func TestSelfPathNeverNamesCfd(t *testing.T) {
	dir := pathToThisBinary(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	only := t.TempDir()
	for _, link := range []string{filepath.Join(dir, "cfd"), filepath.Join(only, "cfd")} {
		if err = os.Symlink(exe, link); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string]string{
		only + string(os.PathListSeparator) + dir: filepath.Join(dir, "cloudfield"),
		only: exe,
	} {
		t.Setenv("PATH", path)
		if got, err := SelfPath(); err != nil || got != want {
			t.Errorf("PATH %q: SelfPath = %q, %v; want %q", path, got, err, want)
		}
	}
}

// macOS reports the path a binary was started by, so a start through a cfd
// link off PATH saves the cloudfield beside it, through the same directory: a
// versioned install reached by a current link keeps working after the next
// version replaces it.
func TestSelfPathStartedAsCfdNamesTheCloudfieldBesideIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a per-user Windows install has no symlinks")
	}
	root := t.TempDir()
	v1 := filepath.Join(root, "v1")
	if err := os.Mkdir(v1, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v1, "cloudfield"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("cloudfield", filepath.Join(v1, "cfd")); err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(root, "current")
	if err := os.Symlink("v1", current); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	executable = func() (string, error) { return filepath.Join(current, "cfd"), nil }
	t.Cleanup(func() { executable = os.Executable })
	want := filepath.Join(current, "cloudfield")
	if got, err := SelfPath(); err != nil || got != want {
		t.Errorf("started as %s: SelfPath = %q, %v; want %q", filepath.Join(current, "cfd"), got, err, want)
	}
}

func TestSelfPathNamesCloudfieldOnlyWhenItRunsThisBinary(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := pathToThisBinary(t)
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "cloudfield"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{dir: filepath.Join(dir, "cloudfield"), other: exe, t.TempDir(): exe} {
		t.Setenv("PATH", path)
		got, err := SelfPath()
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("PATH %q: SelfPath = %q, want %q", path, got, want)
		}
		command, err := EdgeSSHCommand()
		if err != nil {
			t.Fatal(err)
		}
		if want = shellquote.Quote(want) + " edge-ssh"; command != want {
			t.Errorf("PATH %q: EdgeSSHCommand = %q, want %q", path, command, want)
		}
	}
}
