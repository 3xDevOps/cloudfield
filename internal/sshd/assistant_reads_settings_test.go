package sshd

import (
	"context"
	"net"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// memberReadSocket serves member's assistant tool socket over this server
// with assistant-access on, as during a turn the member started.
func memberReadSocket(t *testing.T, e *testEnv, member domain.MemberID) *protocol.Client {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &tools.Server{Caller: e.srv.AssistantLocal(member), Member: string(member), Access: true,
		AdmitRead: func(context.Context, string) (func(), *protocol.Error) { return func() {}, nil }}
	go func() { _ = srv.Serve(t.Context(), ln) }()
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return protocol.NewClient(conn)
}

func configEnv(t *testing.T) *testEnv {
	t.Helper()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return newTestEnv(t, func(c *Config) {
		c.Homes = homes
		c.Config = NewConfigBackend(homes, c.Store)
	})
}

// TestEnvironmentAndConfigAreNotReachable: with assistant-access on, the
// raw tool socket neither lists nor reads the member's agent config files,
// nor reads a workspace's environment.
func TestEnvironmentAndConfigAreNotReachable(t *testing.T) {
	t.Parallel()
	e := configEnv(t)
	if _, err := e.srv.cfg.Homes.ConfigWrite(context.Background(), e.member.ID, "claude", ".claude", "settings.json",
		[]byte(`{"env":{"API_TOKEN":"value"}}`), "", nil); err != nil {
		t.Fatal(err)
	}
	c := memberReadSocket(t, e, e.member.ID)
	for method, params := range map[string]any{
		protocol.MethodConfigRoots:             struct{}{},
		protocol.MethodConfigTree:              protocol.ConfigTreeParams{Harness: "claude"},
		protocol.MethodConfigRead:              protocol.ConfigReadParams{Harness: "claude", Path: "settings.json"},
		protocol.MethodWorkspaceEnvironmentGet: protocol.WorkspaceEnvironmentGetParams{WorkspaceID: string(e.ws.ID)},
	} {
		if err := c.Call(method, params, nil); rpcCode(err) != protocol.CodeMethodNotFound {
			t.Errorf("%s through the assistant's socket = %v, want method not found", method, err)
		}
	}
}

// TestHomeMethodsAreNotReachable: with assistant-access on, no home.*
// method is served on the assistant's tool socket.
func TestHomeMethodsAreNotReachable(t *testing.T) {
	t.Parallel()
	e := configEnv(t)
	c := memberReadSocket(t, e, e.member.ID)
	for _, method := range []string{protocol.MethodHomeTree, protocol.MethodHomeRead, protocol.MethodHomeWrite, protocol.MethodHomeMkdir,
		protocol.MethodHomeRename, protocol.MethodHomeRemove, protocol.MethodHomeUpload, protocol.MethodHomeDownload, protocol.MethodHomeLocks} {
		if err := c.Call(method, struct{}{}, nil); rpcCode(err) != protocol.CodeMethodNotFound {
			t.Errorf("%s through the assistant's socket = %v, want method not found", method, err)
		}
	}
}
