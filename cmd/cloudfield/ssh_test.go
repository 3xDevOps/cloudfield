package main

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/testhome"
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
	const host = "run-gejd5cbk74.cloudfield"
	if argv, err = sshArgv([]string{host}); err != nil || argv[len(argv)-1] != "run-gejd5cbk74.cloudfield" {
		t.Fatalf("argv for %s = %q %v", host, argv, err)
	}
	if _, err = sshArgv(nil); err == nil || !strings.Contains(err.Error(), named(sshUsage)) {
		t.Fatalf("no session = %v, want the usage", err)
	}
}

func TestSSHStdioNeedsALink(t *testing.T) {
	testhome.Isolate(t)
	for _, host := range []string{"run-gejd5cbk74", "run-gejd5cbk74.cloudfield"} {
		if err := runSSH([]string{"--stdio", host}); !errors.Is(err, cli.ErrNotLinked) {
			t.Fatalf("ssh --stdio %s without a link = %v, want %v", host, err, cli.ErrNotLinked)
		}
	}
}

// ssh passes on whatever host name a link or a repository gave it, so a name
// that is not a run's is refused before the link is read or anything dialed.
func TestSSHRefusesAHostThatIsNotARun(t *testing.T) {
	testhome.Isolate(t)
	for _, host := range []string{"$(touch pwned).cloudfield", "a'; touch pwned; '.cloudfield", "-oProxyCommand=id.cloudfield", "*.cloudfield", "run.other.cloudfield", "run.example"} {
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
