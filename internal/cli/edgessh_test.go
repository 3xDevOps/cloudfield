package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

// pathToThisBinary makes PATH one directory holding aether, a link to the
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
	if err = os.Symlink(exe, filepath.Join(dir, "aether")); err != nil {
		t.Fatal(err)
	}
	switch cloudfield {
	case "link":
		err = os.Symlink("aether", filepath.Join(dir, "cloudfield"))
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
// that runs this binary: what reads the saved value knows only aether and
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

func TestSelfPathNamesCloudfieldOnlyWhenItRunsThisBinary(t *testing.T) {
	for cloudfield, want := range map[string]string{"link": "cloudfield", "other": "aether", "": "aether"} {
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
