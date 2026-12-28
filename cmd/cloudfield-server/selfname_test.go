package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/version"
)

// TestHelpNamesTheServerCommandThatRunsIt runs this binary installed as
// cloudfield-server under three layouts: help, a command's help, the version
// line and the error prefix name cfd-server only where the cfd-server PATH
// finds is the link beside it, else cloudfield-server, whichever server
// name ran it.
func TestHelpNamesTheServerCommandThatRunsIt(t *testing.T) {
	if argv := os.Getenv("CLOUDFIELD_SERVER_TEST_ARGV"); argv != "" {
		os.Args = strings.Split(argv, "\x1f")
		main()
		return
	}
	copyTo := func(dir string) {
		self, err := os.Open(os.Args[0])
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = self.Close() }()
		f, err := os.OpenFile(filepath.Join(dir, "cloudfield-server"), os.O_CREATE|os.O_WRONLY, 0o755)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.Copy(f, self); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	linked := t.TempDir()
	copyTo(linked)
	if err := os.Symlink("cloudfield-server", filepath.Join(linked, "cfd-server")); err != nil {
		t.Fatal(err)
	}
	bare := t.TempDir()
	copyTo(bare)
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "cfd-server"), []byte("#!/bin/sh\necho another program\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(dir, path, arg0 string, args ...string) (string, string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(dir, "cloudfield-server"), "-test.run=^TestHelpNamesTheServerCommandThatRunsIt$")
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "CLOUDFIELD_") && !strings.HasPrefix(kv, "CLOUDFIELD_") && !strings.HasPrefix(kv, "PATH=") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		cmd.Env = append(cmd.Env, "PATH="+path, "HOME="+t.TempDir(),
			"CLOUDFIELD_SERVER_TEST_ARGV="+strings.Join(append([]string{arg0}, args...), "\x1f"))
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		_ = cmd.Run()
		return stdout.String(), stderr.String()
	}

	for _, tc := range []struct {
		layout, dir, path, arg0, name, also string
	}{
		{"cfd-server ours, on PATH", linked, linked, "cloudfield-server", "cfd-server", "cloudfield-server and cloudfield-server still work in place of cfd-server\n"},
		{"cfd-server ours, typed as cloudfield-server", linked, linked, "cloudfield-server", "cfd-server", "cloudfield-server and cloudfield-server still work in place of cfd-server\n"},
		{"another cfd-server first on PATH", linked, other + string(os.PathListSeparator) + linked, "cloudfield-server", "cloudfield-server", ""},
		{"no cfd-server", bare, bare, "cloudfield-server", "cloudfield-server", ""},
	} {
		t.Run(tc.layout, func(t *testing.T) {
			if out, _ := run(tc.dir, tc.path, tc.arg0, "help"); !strings.HasPrefix(out, "usage: "+tc.name+" <command>\n"+tc.also+"\ncommands:\n") ||
				!strings.Contains(out, `run "`+tc.name+` serve -h"`) {
				t.Errorf("help =\n%s\nwant usage naming %s", out, tc.name)
			}
			if out, _ := run(tc.dir, tc.path, tc.arg0, "config", "--help"); !strings.HasPrefix(out, "usage: "+tc.name+" config show") ||
				!strings.Contains(out, "\n       "+tc.name+" config path") || !strings.Contains(out, "sudo "+tc.name+" config set") {
				t.Errorf("config --help =\n%s\nwant usage and example naming %s", out, tc.name)
			}
			if out, _ := run(tc.dir, tc.path, tc.arg0, "version"); !strings.HasPrefix(out, tc.name+" "+version.String()+"\n") {
				t.Errorf("version = %q, want %s %s", out, tc.name, version.String())
			}
			if _, errOut := run(tc.dir, tc.path, tc.arg0, "nope"); !strings.HasPrefix(errOut, tc.name+": unknown command \"nope\"\nusage: "+tc.name+" <command>\n") {
				t.Errorf("nope printed\n%s\nwant the %s: error prefix", errOut, tc.name)
			}
			if _, errOut := run(tc.dir, tc.path, tc.arg0, "sysbox"); !strings.HasPrefix(errOut, tc.name+": usage: "+tc.name+" sysbox status | install\n") {
				t.Errorf("sysbox printed %q, want its usage naming %s", errOut, tc.name)
			}
		})
	}
}
