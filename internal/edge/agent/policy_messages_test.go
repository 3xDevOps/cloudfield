package edgeagent

import (
	"crypto/ed25519"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// Nothing the edge sends reaches the access policy: every message type
// the protocol defines is sent, and the agent announces the same policy
// when it enrolls again.
func TestNoEdgeMessageChangesThePolicy(t *testing.T) {
	now := time.Now()
	principal := edgeproto.Principal{Type: edgeproto.PrincipalAccount, Provider: edgeproto.ProviderGitHub, Subject: "1"}
	messages := map[string]edgeproto.Message{
		"challenge":                edgeproto.Challenge{Version: edgeproto.Version, Nonce: make([]byte, edgeproto.NonceSize), Origin: "https://edge.example.test"},
		"hello":                    edgeproto.Hello{Version: edgeproto.Version, HostKey: newHostKey(t).PublicKey().Marshal(), AccessPolicy: edgeproto.PolicyAccount},
		"ready":                    edgeproto.Ready{ServerID: edgeproto.ServerID(newHostKey(t).PublicKey()), State: edgeproto.StateClaimed, EdgeKey: make([]byte, ed25519.PublicKeySize)},
		"open":                     edgeproto.Open{ConnID: edgeproto.NewConnID(), Ticket: edgeproto.NewToken(), Kind: edgeproto.KindSSH, Grant: "x.y"},
		"open_result":              edgeproto.OpenResult{ConnID: edgeproto.NewConnID()},
		"claim_result":             edgeproto.ClaimResult{ConnID: edgeproto.NewConnID(), Owner: principal},
		"claimed":                  edgeproto.Claimed{ConnID: edgeproto.NewConnID(), Owner: principal},
		"owner_transferred":        edgeproto.OwnerTransferred{ID: edgeproto.NewConnID(), Owner: principal},
		"owner_transfer_result":    edgeproto.OwnerTransferResult{ID: edgeproto.NewConnID(), Owner: principal},
		"ownerless":                edgeproto.Ownerless{},
		"directory":                edgeproto.Directory{Entries: []edgeproto.DirectoryEntry{{Kind: edgeproto.EntryInvitation, Provider: edgeproto.ProviderGitHub, Login: "x", Role: "admin", ExpiresAt: now.Add(time.Hour)}}},
		"device_revoked":           edgeproto.DeviceRevoked{DeviceID: "dev-1"},
		"device_sign_out_applied":  edgeproto.DeviceSignOutApplied{DeviceKey: deviceKeyLine(t), RevokedAt: now},
		"account_deleted":          edgeproto.AccountDeleted{Provider: edgeproto.ProviderGitHub, Subject: "1"},
		"account_deletion_applied": edgeproto.AccountDeletionApplied{Provider: edgeproto.ProviderGitHub, Subject: "1"},
		"unenroll":                 edgeproto.Unenroll{},
		"drain":                    edgeproto.Drain{},
		"home":                     edgeproto.Home{RegionalRelay: "https://relay.example.test"},
		"conn_closed":              edgeproto.ConnClosed{ConnID: edgeproto.NewConnID()},
		"close_conn":               edgeproto.CloseConn{ConnID: edgeproto.NewConnID()},
		"carried":                  edgeproto.Carried{Conns: []edgeproto.CarriedConn{{ConnID: edgeproto.NewConnID()}}},
		"signing":                  edgeproto.Signing{},
		"ping":                     edgeproto.Ping{},
		"pong":                     edgeproto.Pong{},
	}
	defined := protocolMessageTypes(t)
	if sent := slices.Sorted(maps.Keys(messages)); !slices.Equal(sent, slices.Sorted(maps.Keys(defined))) {
		t.Fatalf("the protocol defines messages %v; this test sends %v", slices.Sorted(maps.Keys(defined)), sent)
	}

	edge := newFakeEdge(t)
	a := newAgentWith(t, Config{EdgeURL: edge.srv.URL, DataDir: t.TempDir(), SSH: newFakeSSH()})
	run(t, a)
	nextHello(t, edge)
	for _, name := range slices.Sorted(maps.Keys(messages)) {
		// Each message goes on its own control connection, which then
		// closes, so the agent enrolls again and announces its policy.
		ec := edge.nextControl(t)
		ec.send(messages[name])
		_ = ec.c.CloseNow()
		if hello := nextHello(t, edge); hello.AccessPolicy != edgeproto.PolicyAccount {
			t.Fatalf("after %s the agent announced %q", name, hello.AccessPolicy)
		}
	}
}

// protocolMessageTypes reads the control message type names the protocol
// package defines from its source, so a new message type fails
// TestNoEdgeMessageChangesThePolicy until it is sent there too.
func protocolMessageTypes(t *testing.T) map[string]bool {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "proto", "control.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "controlType" || len(fn.Body.List) != 1 {
			continue
		}
		ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 1 {
			continue
		}
		if lit, ok := ret.Results[0].(*ast.BasicLit); ok {
			name, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			names[name] = true
		}
	}
	return names
}
