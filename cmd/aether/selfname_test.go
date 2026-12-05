package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/version"
)

// TestHelpNamesTheCommandThatRunsIt runs this binary installed as aether,
// whose start links cfd and cloudfield beside it, under four PATHs: help,
// a command's help, the version line, the error prefix, the flag error and
// help agents name cfd only where the cfd PATH finds is that link, else
// cloudfield by the same proof, else aether.
func TestHelpNamesTheCommandThatRunsIt(t *testing.T) {
	if argv := os.Getenv("AETHER_CLI_TEST_ARGV"); argv != "" {
		os.Args = strings.Split(argv, "\x1f")
		main()
		return
	}
	if runtime.GOOS == "windows" {
		t.Skip("cfd.cmd proof is covered by internal/selfupdate name_windows_test.go")
	}
	dir := t.TempDir()
	self, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = self.Close() }()
	f, err := os.OpenFile(filepath.Join(dir, "aether"), os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(f, self); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	other := func(name string) string {
		d := t.TempDir()
		if werr := os.WriteFile(filepath.Join(d, name), []byte("#!/bin/sh\necho another program\n"), 0o755); werr != nil {
			t.Fatal(werr)
		}
		return d
	}
	sep := string(os.PathListSeparator)
	run := func(path string, args ...string) (string, string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(dir, "aether"), "-test.run=^TestHelpNamesTheCommandThatRunsIt$")
		home := t.TempDir()
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "AETHER_") && !strings.HasPrefix(kv, "CLOUDFIELD_") && !strings.HasPrefix(kv, "PATH=") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		cmd.Env = append(cmd.Env, "PATH="+path, "HOME="+home, "XDG_CONFIG_HOME="+home,
			"AETHER_CLI_TEST_ARGV="+strings.Join(append([]string{"aether"}, args...), "\x1f"))
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		_ = cmd.Run()
		return stdout.String(), stderr.String()
	}

	for _, tc := range []struct {
		layout, path, name, also string
	}{
		{"cfd and cloudfield ours, first on PATH", dir, "cfd", "aether and cloudfield still work in place of cfd\n"},
		{"another cloudfield first on PATH", other("cloudfield") + sep + dir, "cfd", "aether still works in place of cfd\n"},
		{"another cfd first on PATH", other("cfd") + sep + dir, "cloudfield", ""},
		{"no name of ours on PATH", t.TempDir(), "aether", ""},
	} {
		t.Run(tc.layout, func(t *testing.T) {
			if out, _ := run(tc.path); !strings.HasPrefix(out, "usage: "+tc.name+" <command> [args]\n"+tc.also+"\ncommands:\n") ||
				!strings.Contains(out, "\nstart: "+tc.name+" status shows") {
				t.Errorf("help =\n%s\nwant usage and start naming %s", out, tc.name)
			}
			if out, _ := run(tc.path, "link", "--help"); !strings.HasPrefix(out, "usage: "+tc.name+" link <host:port>") ||
				!strings.Contains(out, "\nexample:\n  "+tc.name+" link ") {
				t.Errorf("link --help =\n%s\nwant usage and example naming %s", out, tc.name)
			}
			if out, _ := run(tc.path, "version"); !strings.HasPrefix(out, tc.name+" "+version.String()+"\n") {
				t.Errorf("version = %q, want %s %s", out, tc.name, version.String())
			}
			if _, errOut := run(tc.path, "nope"); !strings.HasSuffix(errOut, "\n"+tc.name+": unknown command \"nope\"\n") {
				t.Errorf("nope printed\n%s\nwant the %s: error prefix", errOut, tc.name)
			}
			if _, errOut := run(tc.path, "sessions", "--nope"); !strings.Contains(errOut, "; see "+tc.name+" sessions --help\n") {
				t.Errorf("sessions --nope printed %q, want the help command naming %s", errOut, tc.name)
			}
			guide, _ := run(tc.path, "help", "agents")
			for _, want := range []string{
				"`" + tc.name + " status`\nkeeps naming `cloudfield agent login`",
				"\n" + tc.name + " agent login claude --as work    # add a login named work\n",
				"run `cloudfield help agents` (use `aether` wherever",
				"prints the\n`cloudfield device approve` command",
			} {
				if !strings.Contains(guide, want) {
					t.Errorf("help agents lacks %q", want)
				}
			}
		})
	}
}

// Each place agentsGuide keeps as written is still in docs/agents.md, so a
// rewrapped guide cannot let a quote become the local name unnoticed.
func TestAgentsGuideFindsEveryQuote(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "agents.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, quote := range agentsQuotes {
		if !strings.Contains(string(guide), quote) {
			t.Errorf("docs/agents.md no longer contains %q", quote)
		}
	}
	if got := agentsGuide(string(guide), "cloudfield"); got != string(guide) {
		t.Error("agentsGuide changed the guide for cloudfield")
	}
}
