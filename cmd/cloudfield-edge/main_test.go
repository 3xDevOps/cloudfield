package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNameOf(t *testing.T) {
	for argv0, want := range map[string]string{
		"/usr/local/bin/cloudfield-edge":  "cloudfield-edge",
		"cloudfield-edge":                 "cloudfield-edge",
		"/usr/local/bin/cloudfield-edge":      "cloudfield-edge",
		"cloudfield-edge-linux-amd64":         "cloudfield-edge",
		"/tmp/go-build123/b001/edge.test": "cloudfield-edge",
	} {
		if got := nameOf(argv0); got != want {
			t.Errorf("nameOf(%q) = %q, want %q", argv0, got, want)
		}
	}
}

// TestServeNamesItself runs serve as cloudfield-edge, as the image's
// entrypoint does: its log lines, hints and refusals say cloudfield-edge.
func TestServeNamesItself(t *testing.T) {
	link := filepath.Join(t.TempDir(), "cloudfield-edge")
	if err := os.Symlink(os.Args[0], link); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	secretFile := filepath.Join(t.TempDir(), "github-client-secret")
	if err := os.WriteFile(secretFile, []byte(fakeSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := serveCommand(filepath.Join(t.TempDir(), "data"), empty, secretFile)
	cmd.Path, cmd.Args[0] = link, link
	if p := startEdgeCommand(t, cmd); strings.Contains(p.stderr.String(), "cloudfield-edge") {
		t.Errorf("cloudfield-edge serve logs the old name:\n%s", p.stderr.String())
	}

	refused := edgeCommand(empty, nil, "serve")
	refused.Path, refused.Args[0] = link, link
	out, err := refused.CombinedOutput()
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if err == nil || !strings.HasPrefix(lines[len(lines)-1], "cloudfield-edge: ") {
		t.Errorf("cloudfield-edge serve with no settings: %v, want a refusal starting cloudfield-edge:\n%s", err, out)
	}
}

// TestRelayNamesItself: a regional relay started as cloudfield-edge says
// so in its refusals.
func TestRelayNamesItself(t *testing.T) {
	link := filepath.Join(t.TempDir(), "cloudfield-edge")
	if err := os.Symlink(os.Args[0], link); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	refused := edgeCommand(empty, nil, "relay")
	refused.Path, refused.Args[0] = link, link
	out, err := refused.CombinedOutput()
	if err == nil || !strings.HasPrefix(string(out), "cloudfield-edge: --regional-origin ") {
		t.Errorf("cloudfield-edge relay with no settings: %v, want a refusal starting cloudfield-edge: --regional-origin\n%s", err, out)
	}
}

// TestCommandNamesItself runs the binary under both of its names, as the
// edge image does, and wants each to say its own in its output.
func TestCommandNamesItself(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"cloudfield-edge", "cloudfield-edge"} {
		link := filepath.Join(dir, name)
		if err := os.Symlink(os.Args[0], link); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(link, "no-such-command")
		cmd.Env = []string{"CLOUDFIELD_EDGE_TEST_MAIN=1"}
		out, err := cmd.CombinedOutput()
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 2 {
			t.Fatalf("%s no-such-command: %v\n%s", name, err, out)
		}
		for _, want := range []string{name + `: unknown command "no-such-command"`, "usage: " + name + " <command>", "(" + name + " serve -h lists"} {
			if !strings.Contains(string(out), want) {
				t.Errorf("%s no-such-command prints no %q:\n%s", name, want, out)
			}
		}

		cmd = exec.Command(link, "version")
		cmd.Env = []string{"CLOUDFIELD_EDGE_TEST_MAIN=1"}
		out, _ = cmd.CombinedOutput()
		if !strings.HasPrefix(string(out), name+" ") {
			t.Errorf("%s version prints %q, want it to start %s", name, out, name)
		}

		cmd = exec.Command(link, "serve", "-h")
		cmd.Env = []string{"CLOUDFIELD_EDGE_TEST_MAIN=1"}
		out, _ = cmd.CombinedOutput()
		if !strings.HasPrefix(string(out), "Usage of "+name+" serve:") ||
			!strings.Contains(string(out), "reviewer account file, as "+name+" reviewer writes it") {
			t.Errorf("%s serve -h names another command:\n%s", name, out)
		}

		cmd = exec.Command(link, "release-check")
		cmd.Env = []string{"CLOUDFIELD_EDGE_TEST_MAIN=1"}
		out, _ = cmd.CombinedOutput()
		if !strings.HasPrefix(string(out), "cloudfield-edge: ") {
			t.Errorf("%s release-check prints %q, want it to start cloudfield-edge:, which released updaters grep for", name, out)
		}

		cmd = exec.Command(link, "servers", "no-such")
		cmd.Env = []string{"CLOUDFIELD_EDGE_TEST_MAIN=1"}
		out, _ = cmd.CombinedOutput()
		if want := name + `: unknown command "servers no-such"`; !strings.Contains(string(out), want) {
			t.Errorf("%s servers no-such prints no %q:\n%s", name, want, out)
		}
	}
}
