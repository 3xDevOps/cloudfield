package main

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/serverunit"
)

func TestMain(m *testing.M) {
	serverunit.AliasResolves = func() bool { return false }
	os.Exit(m.Run())
}

func TestServeHelpNamesCloudfieldVariables(t *testing.T) {
	if os.Getenv("CLOUDFIELD_TEST_SERVE_HELP") != "" {
		os.Args = []string{"/usr/local/bin/cloudfield-server", "serve", "-h"}
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestServeHelpNamesCloudfieldVariables$")
	cmd.Env = []string{"CLOUDFIELD_TEST_SERVE_HELP=1"}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("serve -h: %v, stderr %q", err, stderr.String())
	}
	help := stderr.String()
	for _, name := range []string{"CLOUDFIELD_BROWSER_IMAGE", "CLOUDFIELD_AGENT_DEFINITIONS", "CLOUDFIELD_NO_UPDATE_CHECK", noPicturesEnv} {
		if !strings.Contains(help, name) {
			t.Errorf("serve -h does not name %s:\n%s", name, help)
		}
	}
	if strings.Contains(help, "CLOUDFIELD_") {
		t.Errorf("serve -h names an CLOUDFIELD_ variable:\n%s", help)
	}
}

// A server started with CLOUDFIELD_NO_GITHUB_PICTURES set has no way to
// ask GitHub for a picture.
func TestNoPicturesEnvLeavesNoTransport(t *testing.T) {
	t.Setenv(noPicturesEnv, "")
	if pictureTransport() == nil {
		t.Fatalf("no transport without %s", noPicturesEnv)
	}
	t.Setenv(noPicturesEnv, "1")
	if got := pictureTransport(); got != nil {
		t.Fatalf("transport with %s set = %T, want none", noPicturesEnv, got)
	}
}

func TestSessionCLINames(t *testing.T) {
	if name := os.Getenv("CLOUDFIELD_SERVER_ARGV0"); name != "" {
		os.Args = []string{"/usr/local/bin/" + name, "--help"}
		main()
		return
	}
	help := func(name string) string {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestSessionCLINames$")
		cmd.Env = append(os.Environ(), "CLOUDFIELD_SERVER_ARGV0="+name)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s --help: %v, stderr %q", name, err, stderr.String())
		}
		return string(out)
	}
	server, old := help("cloudfield-server"), help("cloudfield-internal")
	if old == server || !strings.HasPrefix(old, "usage: cloudfield-internal <command>") {
		t.Fatalf("cloudfield-internal --help printed the server usage:\n%s", old)
	}
	// Usage shows the name the command was run by; no help line names a
	// persisted path.
	if got, want := help("cloudfield-internal"), strings.ReplaceAll(old, "cloudfield-internal", "cloudfield-internal"); got != want {
		t.Fatalf("cloudfield-internal --help =\n%s\nwant the cloudfield-internal help under its own name:\n%s", got, want)
	}
}
