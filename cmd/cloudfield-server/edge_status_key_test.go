package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	edgeagent "github.com/cloudfield-ai/cloudfield/internal/edge/agent"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/server"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
	"golang.org/x/crypto/ssh"
)

const edgeArgsEnv = "CLOUDFIELD_SERVER_EDGE_ARGS"

func TestEdgeCommandProcess(t *testing.T) {
	raw := os.Getenv(edgeArgsEnv)
	if raw == "" {
		t.Skip("runs main for the edge status tests")
	}
	var args []string
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		t.Fatal(err)
	}
	os.Args = append([]string{"cloudfield-server", "edge"}, args...)
	main()
}

func runEdgeCommand(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestEdgeCommandProcess$")
	cmd.Env = append(os.Environ(), edgeArgsEnv+"="+string(raw))
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	var exit *exec.ExitError
	if err = cmd.Run(); err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return out.String(), errOut.String(), cmd.ProcessState.ExitCode()
}

func writeEdgeConfig(t *testing.T, dataDir string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "server.conf")
	if err := serversetup.WriteConfig(path, map[string]string{"data-dir": dataDir, "edge-url": edgeagent.DefaultURL}); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEdgeStatusShowsServerPublicKey(t *testing.T) {
	dir := t.TempDir()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	keyPath := server.HostKeyPath(dir)
	if err = os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	id := edgeproto.ServerID(sshPub)
	encoded := base64.RawURLEncoding.EncodeToString(pub)
	if len(encoded) != 43 {
		t.Fatalf("encoded key is %d characters, want 43", len(encoded))
	}

	// The label column is as wide as its longest label plus two spaces.
	table := func(width int, keyRow string) string {
		row := func(label, value string) string { return fmt.Sprintf("%-*s%s\n", width, label, value) }
		next, command, _ := strings.Cut(serviceLogNext(), "\t")
		return row("edge", edgeagent.DefaultURL) +
			row("server id", id) +
			keyRow +
			row("connector", edgeagent.DefaultURL+"/mcp/"+id+"  (add it to a supported MCP client; get a code: cloudfield mcp)") +
			row("edge key", "not pinned yet; the server pins it when it first connects") +
			row("owner", "none; get a claim code with `"+selfupdate.ServerCommand()+" edge claim-code`") +
			row("connection", "never connected: no server using "+dir+" has recorded an attempt to reach the edge") +
			row("why", "the service is not running, is still starting, exits during startup, or started before edge-url was set and needs a restart") +
			row(next, command)
	}
	config := writeEdgeConfig(t, dir)
	for _, tt := range []struct {
		name string
		args []string
		want string
	}{
		{"default", nil, table(12, "")},
		{"with the key", []string{"--show-server-public-key"}, table(19, "server public key  "+encoded+"\n")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, code := runEdgeCommand(t, append([]string{"status", "--config", config}, tt.args...)...)
			if code != 3 || stdout != tt.want {
				t.Errorf("exit %d, want 3; stdout:\n%s\nwant:\n%s\nstderr:\n%s", code, stdout, tt.want, stderr)
			}
		})
	}
}

func TestEdgeStatusRefusesToShowAnUnsupportedPublicKey(t *testing.T) {
	dir := t.TempDir()
	writeDSAHostKey(t, dir)
	config := writeEdgeConfig(t, dir)
	if stdout, stderr, code := runEdgeCommand(t, "status", "--config", config); code != 3 || !strings.Contains(stdout, "\nsigning     ") {
		t.Errorf("default status: exit %d, want 3; stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	stdout, stderr, code := runEdgeCommand(t, "status", "--config", config, "--show-server-public-key")
	const want = "--show-server-public-key needs an Ed25519 host key; this server's host key is ssh-dss\n"
	if code != 1 || stdout != "" || !strings.HasSuffix(stderr, want) {
		t.Errorf("exit %d, want 1; stdout %q, want none; stderr %q, want suffix %q", code, stdout, stderr, want)
	}
}

func TestShowServerPublicKeyIsAStatusFlag(t *testing.T) {
	config := writeEdgeConfig(t, t.TempDir())
	_, stderr, code := runEdgeCommand(t, "claim-code", "--config", config, "--show-server-public-key")
	if code != 2 || !strings.Contains(stderr, "flag provided but not defined: -show-server-public-key") {
		t.Errorf("claim-code: exit %d, want 2; stderr:\n%s", code, stderr)
	}
}

func TestShowServerPublicKeyIsNotAConfigOption(t *testing.T) {
	for _, tt := range []struct {
		name  string
		value string
		args  []string
	}{
		{"true", "true", nil},
		{"false", "false", nil},
		{"not a boolean", "maybe", nil},
		{"with the flag", "true", []string{"--show-server-public-key"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			config := filepath.Join(t.TempDir(), "server.conf")
			if err := serversetup.WriteConfig(config, map[string]string{
				"data-dir": t.TempDir(), "edge-url": edgeagent.DefaultURL, "show-server-public-key": tt.value,
			}); err != nil {
				t.Fatal(err)
			}
			stdout, stderr, code := runEdgeCommand(t, append([]string{"status", "--config", config}, tt.args...)...)
			const want = `serversetup: unknown option "show-server-public-key"` + "\n"
			if code != 1 || stdout != "" || !strings.HasSuffix(stderr, want) {
				t.Errorf("exit %d, want 1; stdout %q, want none; stderr %q, want suffix %q", code, stdout, stderr, want)
			}
		})
	}
}
