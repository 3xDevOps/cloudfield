package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
)

func TestLinkSecondNamePrintsTheCommandOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no command to print")
	}
	config := t.TempDir()
	t.Setenv(cli.ConfigDirEnv, config)
	t.Setenv(envname.New(cli.ConfigDirEnv), config)
	calls := 0
	refused := fmt.Errorf("symlink cloudfield /opt/bin/cloudfield: %w\nrun: sudo ln -s cloudfield /opt/bin/cloudfield", fs.ErrPermission)
	linkSecondNames = func(string) error { calls++; return refused }
	t.Cleanup(func() { linkSecondNames = selfupdate.Link })

	var unwatched, first, second bytes.Buffer
	linkSecondName(&unwatched, false)
	if unwatched.Len() != 0 {
		t.Errorf("a start nobody watches printed %q", unwatched.String())
	}
	linkSecondName(&first, true)
	linkSecondName(&second, true)
	if calls != 3 {
		t.Fatalf("tried the link %d times, want at every start", calls)
	}
	if got := first.String(); !strings.HasPrefix(got, "warning: ") || !strings.HasSuffix(got, "run: sudo ln -s cloudfield /opt/bin/cloudfield\n") {
		t.Errorf("first start printed %q", got)
	}
	if second.Len() != 0 {
		t.Errorf("second start printed %q, want nothing", second.String())
	}

	// Another directory is another command to run, and each is said once.
	if err := os.WriteFile(filepath.Join(config, "cloudfield", "second-name-hint"), []byte("/elsewhere\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var moved, again bytes.Buffer
	linkSecondName(&moved, true)
	if moved.Len() == 0 {
		t.Error("a CLI in another directory printed nothing")
	}
	linkSecondName(&again, true)
	if got, _ := os.ReadFile(filepath.Join(config, "cloudfield", "second-name-hint")); again.Len() != 0 || !strings.HasPrefix(string(got), "/elsewhere\n") {
		t.Errorf("after two directories: printed %q, remembers %q", again.String(), got)
	}
}

// A directory a release before cfd told about cloudfield is told once
// more, now that the command names cfd too.
func TestLinkSecondNameTellsADirectoryToldBeforeCfd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no command to print")
	}
	config := t.TempDir()
	t.Setenv(cli.ConfigDirEnv, config)
	t.Setenv(envname.New(cli.ConfigDirEnv), config)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(self)
	hint := filepath.Join(config, "cloudfield", "second-name-hint")
	if err = os.MkdirAll(filepath.Dir(hint), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(hint, []byte(dir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused := fmt.Errorf("symlink cloudfield %s/cfd: %w\nrun: sudo ln -s cloudfield %s/cfd", dir, fs.ErrPermission, dir)
	linkSecondNames = func(string) error { return refused }
	t.Cleanup(func() { linkSecondNames = selfupdate.Link })

	var first, second bytes.Buffer
	linkSecondName(&first, true)
	linkSecondName(&second, true)
	if !strings.HasSuffix(first.String(), "run: sudo ln -s cloudfield "+dir+"/cfd\n") {
		t.Errorf("first start printed %q, want the cfd command", first.String())
	}
	if second.Len() != 0 {
		t.Errorf("second start printed %q, want nothing", second.String())
	}
}

func TestLinkSecondNameIsSilentWhenItNeedNotSpeak(t *testing.T) {
	config := t.TempDir()
	t.Setenv(cli.ConfigDirEnv, config)
	t.Setenv(envname.New(cli.ConfigDirEnv), config)
	t.Cleanup(func() { linkSecondNames = selfupdate.Link })
	for name, err := range map[string]error{
		"linked":        nil,
		"another error": fmt.Errorf("symlink: %w", fs.ErrInvalid),
	} {
		linkSecondNames = func(string) error { return err }
		var out bytes.Buffer
		linkSecondName(&out, true)
		if out.Len() != 0 {
			t.Errorf("%s: printed %q", name, out.String())
		}
		if _, statErr := os.Stat(filepath.Join(config, "cloudfield", "second-name-hint")); statErr == nil {
			t.Errorf("%s: remembered a hint it never gave", name)
		}
	}
}
