package main

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/testhome"
)

func TestSSHArgvPutsTheRunOptionsAheadOfTheCallers(t *testing.T) {
	testhome.Isolate(t)
	argv, err := sshArgv([]string{"-L", "3000:localhost:3000", "-o", "ProxyCommand=evil", "run-gejd5cbk74", "ls", "-la"})
	if err != nil {
		t.Fatal(err)
	}
	options, err := cli.RunSSHOptions()
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, o := range options {
		want = append(want, "-o", o.Key+"="+o.Value)
	}
	want = append(want, "-L", "3000:localhost:3000", "-o", "ProxyCommand=evil", "run-gejd5cbk74.cloudfield", "ls -la")
	if !slices.Equal(argv, want) {
		t.Fatalf("argv = %q\nwant   %q", argv, want)
	}
	if argv[1] != "HostName=%h" || !strings.Contains(argv[3], " ssh --stdio ") || !strings.Contains(argv[3], "%h") {
		t.Fatalf("leading options = %q, want the host name pinned and this binary as the ProxyCommand", argv[:4])
	}

	// A host already written in full is not suffixed twice.
	for _, host := range []string{"run-gejd5cbk74.cloudfield", "run-gejd5cbk74.cloudfield"} {
		if argv, err = sshArgv([]string{host}); err != nil || argv[len(argv)-1] != "run-gejd5cbk74.cloudfield" {
			t.Fatalf("argv for %s = %q %v", host, argv, err)
		}
	}
	if _, err = sshArgv(nil); err == nil || !strings.Contains(err.Error(), named(sshUsage)) {
		t.Fatalf("no session = %v, want the usage", err)
	}
}

func TestSSHStdioNeedsALink(t *testing.T) {
	testhome.Isolate(t)
	for _, host := range []string{"run-gejd5cbk74.cloudfield", "run-gejd5cbk74.cloudfield"} {
		if err := runSSH([]string{"--stdio", host}); !errors.Is(err, cli.ErrNotLinked) {
			t.Fatalf("ssh --stdio %s without a link = %v, want %v", host, err, cli.ErrNotLinked)
		}
	}
}

// An installer replaces the binary and runs no ssh-config, so the first
// command of the new CLI is what lets ssh resolve <id>.cloudfield through the
// block file v0.10.0's ssh-config wrote.
func TestFirstCommandAfterAnInstallerResolvesCloudfieldHosts(t *testing.T) {
	if os.Getenv("CLOUDFIELD_SSH_START_HELPER") == "1" {
		os.Args = []string{os.Args[0], "version"}
		main()
		return
	}
	if runtime.GOOS == "windows" {
		t.Skip("the ssh -G check runs on Linux and macOS")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh on PATH")
	}
	home := testhome.Isolate(t)
	result, err := cli.InstallSSHConfig()
	if err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(result.Hosts)
	if err != nil {
		t.Fatal(err)
	}
	released := strings.Replace(strings.Replace(string(written), "`cloudfield ssh-config`", "`cloudfield ssh-config`", 1), "Host *.cloudfield *.cloudfield\n", "Host *.cloudfield\n", 1)
	if err = os.WriteFile(result.Hosts, []byte(released), 0o600); err != nil {
		t.Fatal(err)
	}
	proxy := func() string {
		out, gerr := exec.Command("ssh", "-G", "-F", result.Config, "run-gejd5cbk74.cloudfield").Output()
		if gerr != nil {
			t.Fatalf("ssh -G: %v", gerr)
		}
		for _, line := range strings.Split(string(out), "\n") {
			if value, ok := strings.CutPrefix(line, "proxycommand "); ok {
				return value
			}
		}
		return ""
	}
	if got := proxy(); got != "" {
		t.Fatalf("before the first command, run-gejd5cbk74.cloudfield has ProxyCommand %q", got)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), "CLOUDFIELD_SSH_START_HELPER=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cloudfield version = %v:\n%s", err, out)
	}
	if got := proxy(); !strings.Contains(got, " ssh --stdio '%h'") {
		t.Fatalf("after the first command, ssh -G run-gejd5cbk74.cloudfield has ProxyCommand %q in %s", got, home)
	}
}

// ssh passes on whatever host name a link or a repository gave it, so a name
// that is not a run's is refused before the link is read or anything dialed.
func TestSSHRefusesAHostThatIsNotARun(t *testing.T) {
	testhome.Isolate(t)
	for _, host := range []string{"$(touch pwned).cloudfield", "a'; touch pwned; '.cloudfield", "-oProxyCommand=id.cloudfield", "*.cloudfield", "run.other.cloudfield", "$(touch pwned).cloudfield", "*.cloudfield"} {
		for name, err := range map[string]error{
			"ssh --stdio": runSSH([]string{"--stdio", host}),
			"ssh":         runSSH([]string{"--", host, "true"}),
		} {
			if err == nil || errors.Is(err, cli.ErrNotLinked) || !strings.Contains(err.Error(), "does not name a session") {
				t.Errorf("cloudfield %s %q = %v, want the host refused as no session", name, host, err)
			}
		}
	}
}
