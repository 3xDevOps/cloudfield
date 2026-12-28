package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

// pathToThisBinary makes PATH one directory holding cloudfield, a link to the
// running test binary, and beside it cloudfield as cloudfield says: "link"
// is the relative link selfupdate.Link makes, "other" another program,
// "" nothing.
func pathToThisBinary(t *testing.T, cloudfield string) string {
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
	switch cloudfield {
	case "link":
		err = os.Symlink("cloudfield", filepath.Join(dir, "cloudfield"))
	case "other":
		err = os.WriteFile(filepath.Join(dir, "cloudfield"), []byte("#!/bin/sh\n"), 0o755)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return dir
}

// A saved command never names cfd, even where it is the only name on PATH
// that runs this binary: what reads the saved value knows only cloudfield and
// cloudfield.
func TestSelfPathNeverNamesCfd(t *testing.T) {
	dir := pathToThisBinary(t, "link")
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
	for cloudfield, want := range map[string]string{"link": "cloudfield", "other": "cloudfield", "": "cloudfield"} {
		dir := pathToThisBinary(t, cloudfield)
		got, err := SelfPath()
		if err != nil {
			t.Fatal(err)
		}
		if want = filepath.Join(dir, want); got != want {
			t.Errorf("cloudfield %q: SelfPath = %q, want %q", cloudfield, got, want)
		}
		command, err := EdgeSSHCommand()
		if err != nil {
			t.Fatal(err)
		}
		if want = shellquote.Quote(want) + " edge-ssh"; command != want {
			t.Errorf("cloudfield %q: EdgeSSHCommand = %q, want %q", cloudfield, command, want)
		}
	}
}
