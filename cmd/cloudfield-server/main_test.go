package main

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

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
	if !strings.Contains(help, "a super admin binds it to with cloudfield member link --reviewer") {
		t.Error("serve -h must name the super admin role for reviewer binding")
	}
	for _, name := range []string{"CLOUDFIELD_BROWSER_IMAGE", "CLOUDFIELD_AGENT_DEFINITIONS", "CLOUDFIELD_NO_UPDATE_CHECK", noPicturesEnv} {
		if !strings.Contains(help, name) {
			t.Errorf("serve -h does not name %s:\n%s", name, help)
		}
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
	server, internal := help("cloudfield-server"), help("cloudfield-internal")
	if internal == server || !strings.HasPrefix(internal, "usage: cloudfield-internal <command>") {
		t.Fatalf("cloudfield-internal --help printed the server usage:\n%s", internal)
	}
}
