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

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/version"
)

func installTestCLI(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "cloudfield")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	self, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = self.Close() }()
	f, err := os.OpenFile(bin, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(f, self); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	return bin
}

// Run handoff tests with cfd on PATH so a local command differs from
// the cloudfield command to give someone on another machine.
func rerunAsCfd(t *testing.T) bool {
	t.Helper()
	if os.Getenv("CLOUDFIELD_TEST_AS_CFD") != "" {
		if name := cli.SelfCommand(); name != "cfd" {
			t.Fatalf("local command = %q, want cfd", name)
		}
		return false
	}
	dir := t.TempDir()
	bin := installTestCLI(t, dir)
	if err := selfupdate.Link(dir); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), "CLOUDFIELD_TEST_AS_CFD=1", "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("running as cfd: %v\n%s", err, out)
	}
	return true
}

// TestHelpNamesTheCommandThatRunsIt runs this binary installed as cloudfield,
// whose start links cfd beside it, under four PATHs: help,
// a command's help, the version line, the error prefix, the flag error,
// a usage refusal, error and hint of the workspace and agent commands, of
// the session, answer and link commands and of the rest, and
// help agents name cfd only where the cfd PATH finds is that link, else
// cloudfield.
func TestHelpNamesTheCommandThatRunsIt(t *testing.T) {
	if argv := os.Getenv("CLOUDFIELD_CLI_TEST_ARGV"); argv != "" {
		os.Args = strings.Split(argv, "\x1f")
		main()
		return
	}
	if runtime.GOOS == "windows" {
		t.Skip("cfd.cmd proof is covered by internal/selfupdate name_windows_test.go")
	}
	dir := t.TempDir()
	bin := installTestCLI(t, dir)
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
		cmd := exec.Command(bin, "-test.run=^TestHelpNamesTheCommandThatRunsIt$")
		home := t.TempDir()
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "CLOUDFIELD_") && !strings.HasPrefix(kv, "PATH=") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		cmd.Env = append(cmd.Env, "PATH="+path, "HOME="+home, "XDG_CONFIG_HOME="+home,
			"CLOUDFIELD_CLI_TEST_ARGV="+strings.Join(append([]string{"cloudfield"}, args...), "\x1f"))
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		_ = cmd.Run()
		return stdout.String(), stderr.String()
	}

	for _, tc := range []struct {
		layout, path, name, also string
	}{
		{"cfd and cloudfield ours, first on PATH", dir, "cfd", "cloudfield still works in place of cfd\n"},
		{"another cloudfield first on PATH", other("cloudfield") + sep + dir, "cfd", ""},
		{"another cfd first on PATH", other("cfd") + sep + dir, "cloudfield", ""},
		{"no name of ours on PATH", t.TempDir(), "cloudfield", ""},
	} {
		t.Run(tc.layout, func(t *testing.T) {
			if out, _ := run(tc.path); !strings.HasPrefix(out, "usage: "+tc.name+" <command> [args]\n"+tc.also+"\ncommands:\n") ||
				!strings.Contains(out, "\nstart: "+tc.name+" status shows") {
				t.Errorf("help =\n%s\nwant usage and start naming %s", out, tc.name)
			}
			if out, _ := run(tc.path, "link", "--help"); !strings.HasPrefix(out, "usage: "+tc.name+" link <join-link>") ||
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
			if _, errOut := run(tc.path, "workspace", "access"); !strings.Contains(errOut, tc.name+": usage: "+tc.name+" workspace access <workspace>\n") {
				t.Errorf("workspace access printed %q, want its usage naming %s", errOut, tc.name)
			}
			if _, errOut := run(tc.path, "agent", "logins", "remove", "work"); !strings.Contains(errOut,
				"--yes is required because "+tc.name+" agent logins remove deletes the login's files from Cloudfield: "+tc.name+" agent logins remove work --yes\n") {
				t.Errorf("agent logins remove without a terminal printed %q, want the refusal naming %s", errOut, tc.name)
			}
			if _, errOut := run(tc.path, "workspace", "env", "set", "--secret", "A=b"); !strings.Contains(errOut, "from the command line:\n  "+tc.name+" workspace env set --secret <NAME> < <file>\n") {
				t.Errorf("workspace env set --secret A=b printed %q, want the hint naming %s", errOut, tc.name)
			}
			if _, errOut := run(tc.path, "answer"); !strings.Contains(errOut, tc.name+": usage: "+tc.name+" answer <session-id> <request-id>") {
				t.Errorf("answer printed %q, want its usage naming %s", errOut, tc.name)
			}
			if _, errOut := run(tc.path, "session", "a task", "--agent", "claude", "--login="); !strings.Contains(errOut, "--login needs a name: "+tc.name+" agent logins lists yours\n") {
				t.Errorf("session --login= printed %q, want the refusal naming %s", errOut, tc.name)
			}
			if _, errOut := run(tc.path, "link", "--from-edge", "nope"); !strings.Contains(errOut, `"nope" is not a server id; `+tc.name+" servers lists them\n") {
				t.Errorf("link --from-edge nope printed %q, want the hint naming %s", errOut, tc.name)
			}
			if _, errOut := run(tc.path, "kill"); !strings.Contains(errOut, tc.name+": usage: "+tc.name+" kill <session-id>\n") {
				t.Errorf("kill printed %q, want its usage naming %s", errOut, tc.name)
			}
			if _, errOut := run(tc.path, "sessions", "--needs-you", "--archived"); !strings.Contains(errOut, tc.name+": "+tc.name+" sessions: --needs-you and --archived cannot be used together\n") {
				t.Errorf("sessions --needs-you --archived printed %q, want the refusal naming %s", errOut, tc.name)
			}
			if _, errOut := run(tc.path, "sessions"); !strings.Contains(errOut, tc.name+": not linked; run "+tc.name+" login, then "+tc.name+" servers, or "+tc.name+" link --claim <code> for a server you set up\n") {
				t.Errorf("sessions not linked printed %q, want the refusal naming %s", errOut, tc.name)
			}
			if out, _ := run(tc.path, "status"); !strings.Contains(out, "next        "+tc.name+" login, then "+tc.name+" servers, or "+tc.name+" link --claim <code> for a server you set up\n") {
				t.Errorf("status =\n%s\nwant the next step naming %s", out, tc.name)
			}
			if _, errOut := run(tc.path, "link"); !strings.Contains(errOut, "usage: "+tc.name+" link <join link> ") ||
				!strings.Contains(errOut, "\n       "+tc.name+" link --claim <code | claim link> ") {
				t.Errorf("link printed %q, want the join and claim link usage naming %s", errOut, tc.name)
			}
			if _, errOut := run(tc.path, "link", "cloudfield://claim?edge=https%3A%2F%2Fedge.example&server="+testServerID+"#abcdefghijklmnop"); !strings.Contains(errOut, "goes after --claim: "+tc.name+" link --claim '<claim link>'\n") {
				t.Errorf("link <claim link> printed %q, want the hint naming %s", errOut, tc.name)
			}
			if _, errOut := run(tc.path, "link", testServerID+"-abcdefghijklmnop"); !strings.Contains(errOut, "goes after --claim: "+tc.name+" link --claim <code>\n") {
				t.Errorf("link <code> printed %q, want the hint naming %s", errOut, tc.name)
			}
			if out, _ := run(tc.path, "daemon", "install", "--help"); !strings.Contains(out, "(default: the clone's remote for this server)") {
				t.Errorf("daemon install --help =\n%s\nwant the remote the clone has for this server", out)
			}
			guide, _ := run(tc.path, "help", "agents")
			for _, want := range []string{
				"`" + tc.name + " status`\nkeeps naming `cloudfield agent login`",
				"\n" + tc.name + " agent login claude --as work    # add a login named work\n",
				"run `cloudfield help agents` or `cfd help agents`",
				"The teammate runs\n`cloudfield login`, then `cloudfield link <server id>` or\n`cloudfield link '<invite link>'`",
				"## Add another laptop\n\n**Human only.** Install the [client](client-install.md) on that laptop, then run these commands privately.\n\n```sh\ncloudfield login\ncloudfield servers\n",
				"run\n`" + tc.name + " workspace mirror adopt --workspace",
				"the command fails; run\n`" + tc.name + " resume <session-id>` to wake it first.",
				"\n" + tc.name + ": at most 6 terminal tabs are open; close one and try again\nthe sign-in runs",
				"no longer need: " + tc.name + " terminal status lists them; in " + tc.name + " terminal --tab <name>, quit",
				"Then run " + tc.name + " agent login claude again\n",
				"return to it with: " + tc.name + " agent login claude --attach lgn-…\n",
				"turn it off with: " + tc.name + " agent logins auto work off\n",
				"run " + tc.name + " agent add\nclaude first`",
				"\n" + tc.name + " agent add <agent>\n",
				"`" + tc.name + " agent logins remove: nothing was removed`",
				"because " + tc.name + " agent logins remove deletes the login's files from\nCloudfield: " + tc.name + " agent logins remove personal --yes`",
				"\n" + tc.name + ": your default login is in use by ",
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
	for _, quote := range agentsOutput {
		if n := strings.Count(string(guide), quote); n != 1 {
			t.Errorf("docs/agents.md contains %q %d times, want once", quote, n)
		}
	}
	for _, section := range agentsElsewhere {
		if !strings.Contains(string(guide), "\n"+section) {
			t.Errorf("docs/agents.md no longer has the section %q", section)
		}
	}
	if got := agentsGuide(string(guide), "cloudfield"); got != string(guide) {
		t.Error("agentsGuide changed the guide for cloudfield")
	}
}
