package sshd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/connection"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestConnectionDashboardIdentityAndTab(t *testing.T) {
	who := &fakeWhoIs{id: WhoIsIdentity{Login: "test@example.com", NodeID: "test-node"}}
	e := newTestEnv(t, func(c *Config) { c.WhoIs = who; c.ConnectionSignIn = &connection.SignIns{} })
	m := addTailnetMember(t, e, "test@example.com", domain.RoleCollaborator)
	const origin = "https://test.example"
	s := e.srv
	s.SetTailnetDashboard(origin, nil)
	ctx := t.Context()
	denied := func(ctx context.Context, id domain.MemberID, tab string) {
		t.Helper()
		if _, perr := s.connectionPerson(ctx, id, tab, false); perr == nil {
			t.Fatal("personal authority granted")
		}
	}
	denied(ctx, m.ID, "")
	web := WithConnectionDashboard(ctx, m.ID, "100.64.0.7:4321", origin)
	denied(web, m.ID, "")
	p, perr := s.connectionPerson(web, m.ID, "", true)
	if perr != nil || p.Tab == "" || p.Device != "" {
		t.Fatal(perr)
	}
	if _, perr = s.connectionPerson(WithConnectionDashboard(ctx, m.ID, "100.64.0.7:1234", origin), m.ID, p.Tab, false); perr != nil {
		t.Fatal(perr)
	}
	denied(web, e.member.ID, p.Tab)
	denied(WithConnectionDashboard(ctx, m.ID, "100.64.0.8:1234", origin), m.ID, p.Tab)
	denied(WithConnectionDashboard(ctx, m.ID, "100.64.0.7:1234", "https://other.example"), m.ID, p.Tab)
	denied(context.WithValue(web, assistantCallKey{}, true), m.ID, p.Tab)
	denied(ctx, m.ID, p.Tab)
	denied(domain.WithVia(web, "connector"), m.ID, p.Tab)
	who.set(WhoIsIdentity{Login: "other@example.com"}, nil)
	denied(web, m.ID, p.Tab)
	who.set(WhoIsIdentity{Login: "test@example.com", NodeID: "test-node"}, nil)
	s.SetTailnetDashboard("", nil)
	denied(web, m.ID, p.Tab)
	s.SetTailnetDashboard(origin, nil)
	s.mu.Lock()
	tab := s.connectionTabs[p.Tab]
	tab.expires = time.Now()
	s.connectionTabs[p.Tab] = tab
	s.mu.Unlock()
	denied(web, m.ID, p.Tab)

	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	key := newSigner(t)
	_ = e.mustDialEdge(t, octo, key, "test").Close()
	dev, err := identities(t, e).GetDeviceByCredential(ctx, edgeproto.DeviceKeyLine(key.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	if _, perr := s.connectionPerson(withDevice(dev.Member, dev), dev.Member, "", false); perr != nil {
		t.Fatal(perr)
	}
	denied(withDevice(m.ID, dev), m.ID, "")
	id := connIdentity{member: dev.Member, device: dev.ID, connector: "external"}
	denied(context.WithValue(ctx, connIdentityKey{}, id), dev.Member, "")
	id.connector = ""
	id.direct = true
	expireLease(t, e, key)
	denied(context.WithValue(ctx, connIdentityKey{}, id), dev.Member, "")
}

func TestConnectionPersonalStatusAndRelease(t *testing.T) {
	ctx := t.Context()
	who := &fakeWhoIs{id: WhoIsIdentity{Login: "member@example.com", NodeID: "node"}}
	var enabled atomic.Bool
	dir := t.TempDir()
	homes, homesErr := memberhome.New(filepath.Join(dir, "homes"), filepath.Join(dir, "caches"), nil)
	if homesErr != nil {
		t.Fatal(homesErr)
	}
	e := newScopedTestEnv(t, func(cfg *Config) {
		cfg.WhoIs = who
		cfg.Homes = homes
		cfg.ConnectionAccess = func(context.Context, domain.MemberID) bool { return enabled.Load() }
		service, err := connection.OpenSignIns(ctx, dir, cfg.Store.(*store.DB), func(ctx context.Context, member domain.MemberID, c domain.Connection, check func(context.Context) error, tr mcp.Transport) ([]connection.Tool, error) {
			return []connection.Tool{{Name: "read", Pin: strings.Repeat("a", 64)}}, check(ctx)
		})
		if err != nil {
			t.Fatal(err)
		}
		cfg.ConnectionSignIn = service
		t.Cleanup(func() { _ = service.Close() })
	})
	member := addTailnetMember(t, e, "member@example.com", domain.RoleCollaborator)
	c, err := e.db.CreateConnection(ctx, e.member.ID, domain.ConnectionConfig{Label: "Test", Transport: "http", AuthKind: "bearer", Endpoint: "https://example.com/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	const origin = "https://dashboard.example"
	e.srv.SetTailnetDashboard(origin, nil)
	web := WithConnectionDashboard(ctx, member.ID, "100.64.0.9:5544", origin)
	person, perr := e.srv.connectionPerson(web, member.ID, "", true)
	if perr != nil {
		t.Fatal(perr)
	}
	client := e.srv.Local(member.ID)
	params, _ := json.Marshal(protocol.ConnectionSignInParams{Tab: person.Tab, ConnectionID: c.ID, Generation: c.Generation, Token: "made-up"})
	if _, perr = client.Call(web, protocol.MethodConnectionSignInToken, params); perr == nil {
		t.Fatal("participation")
	}
	enabled.Store(true)
	if _, perr = client.Call(ctx, protocol.MethodConnectionSignInToken, params); perr == nil {
		t.Fatal("generic local")
	}
	data, perr := client.Call(web, protocol.MethodConnectionSignInToken, params)
	var res protocol.ConnectionSignInResult
	if perr != nil || json.Unmarshal(data, &res) != nil || res.Status != "active" || res.Epoch == "" || strings.Contains(string(data), "made-up") {
		t.Fatal(perr)
	}
	m, err := e.db.GetConnectionMember(ctx, member.ID, c.ID, c.Generation)
	if err != nil || m.Epoch != res.Epoch {
		t.Fatal(err)
	}
	tools, err := e.db.ListConnectionTools(ctx, member.ID, m)
	if err != nil || len(tools) != 1 {
		t.Fatal(err)
	}
	payload, inventory, err := e.srv.readSignIns(ctx, member.ID)
	if err != nil || len(payload.SignIns) != 0 || len(inventory.SignIns) != 0 {
		t.Fatal("sign-ins export", err)
	}
	signIn := params
	enabled.Store(false)
	params, _ = json.Marshal(protocol.ConnectionSignInParams{Tab: person.Tab, ConnectionID: c.ID, Epoch: m.Epoch})
	data, perr = client.Call(web, protocol.MethodConnectionSignOut, params)
	if perr != nil || json.Unmarshal(data, &res) != nil || !res.Changed || res.Status != "signed_out" {
		t.Fatal(perr)
	}

	enabled.Store(true)
	if _, perr := client.Call(web, protocol.MethodConnectionSignInToken, signIn); perr != nil {
		t.Fatal(perr)
	}
	remove, _ := json.Marshal(protocol.MemberRemoveParams{MemberID: string(member.ID)})
	if _, perr := e.srv.memberRemove(ctx, e.member.ID, remove); perr != nil {
		t.Fatal(perr)
	}
	files, err := os.ReadDir(filepath.Join(dir, "connections"))
	if err != nil || len(files) != 0 {
		t.Fatal("member cleanup", err)
	}
}
