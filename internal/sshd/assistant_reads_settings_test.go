package sshd

import (
	"context"
	"net"
	"path/filepath"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/protocol"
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

// TestEnvironmentAndConfigReadAreNotReachable: with assistant-access on,
// the raw tool socket lists the member's agent config files by name, but
// reads neither a config file's contents nor a workspace's environment.
func TestEnvironmentAndConfigReadAreNotReachable(t *testing.T) {
	t.Parallel()
	e := configEnv(t)
	if _, err := e.srv.cfg.Homes.ConfigWrite(context.Background(), e.member.ID, "claude", ".claude", "settings.json",
		[]byte(`{"env":{"API_TOKEN":"value"}}`), "", nil); err != nil {
		t.Fatal(err)
	}
	c := memberReadSocket(t, e, e.member.ID)
	var tree protocol.ConfigTreeResult
	if err := c.Call(protocol.MethodConfigTree, protocol.ConfigTreeParams{Harness: "claude"}, &tree); err != nil ||
		!slices.ContainsFunc(tree.Entries, func(en protocol.ConfigTreeEntry) bool { return en.Name == "settings.json" }) {
		t.Fatalf("config.tree = %+v, %v; want settings.json listed", tree, err)
	}
	for method, params := range map[string]any{
		protocol.MethodConfigRead:              protocol.ConfigReadParams{Harness: "claude", Path: "settings.json"},
		protocol.MethodWorkspaceEnvironmentGet: protocol.WorkspaceEnvironmentGetParams{WorkspaceID: string(e.ws.ID)},
	} {
		if err := c.Call(method, params, nil); rpcCode(err) != protocol.CodeMethodNotFound {
			t.Errorf("%s through the assistant's socket = %v, want method not found", method, err)
		}
	}
}

// TestHomeMethodsAreNotReachable: with assistant-access on, no home.*
// method is served on the assistant's tool socket, while the member's
// config roots are.
func TestHomeMethodsAreNotReachable(t *testing.T) {
	t.Parallel()
	e := configEnv(t)
	c := memberReadSocket(t, e, e.member.ID)
	var roots protocol.ConfigRootsResult
	if err := c.Call(protocol.MethodConfigRoots, nil, &roots); err != nil || len(roots.Roots) == 0 {
		t.Fatalf("config.roots = %+v, %v; want the member's roots", roots, err)
	}
	for _, method := range []string{protocol.MethodHomeTree, protocol.MethodHomeRead, protocol.MethodHomeWrite, protocol.MethodHomeMkdir,
		protocol.MethodHomeRename, protocol.MethodHomeRemove, protocol.MethodHomeUpload, protocol.MethodHomeDownload, protocol.MethodHomeLocks} {
		if err := c.Call(method, struct{}{}, nil); rpcCode(err) != protocol.CodeMethodNotFound {
			t.Errorf("%s through the assistant's socket = %v, want method not found", method, err)
		}
	}
}
