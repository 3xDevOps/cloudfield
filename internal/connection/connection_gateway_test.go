package connection_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/connection"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/servergw"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

type gatewayWhoIs struct{ login string }

func (who *gatewayWhoIs) WhoIs(context.Context, string) (sshd.WhoIsIdentity, error) {
	return sshd.WhoIsIdentity{Login: who.login, NodeID: "test-node"}, nil
}

func TestConnectionHTTPSReturnThroughGateway(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := storetest.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	admin := domain.Member{DisplayName: "Admin", TailnetLogin: "admin@example.com", Role: domain.RoleSuperAdmin}
	reader := domain.Member{DisplayName: "Reader", TailnetLogin: "reader@example.com", Role: domain.RoleCollaborator}
	for _, member := range []*domain.Member{&admin, &reader} {
		if err := db.CreateMember(ctx, member); err != nil {
			t.Fatal(err)
		}
	}
	signIns, err := connection.OpenSignIns(ctx, dir, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = signIns.Close() })
	auth, options := connection.UseGatewayOAuthFake(t, signIns)
	c, err := signIns.Configure(ctx, auth.Resource, options, "", false, func() (domain.Connection, error) {
		return db.CreateConnection(ctx, admin.ID, domain.ConnectionConfig{
			Label: "Tracker", Transport: "http", Endpoint: auth.Resource,
			AuthKind: "oauth", OAuthMode: options.ClientMode, OAuthDigest: connection.OAuthDigest(options),
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	bus, err := events.NewInProc(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	who := &gatewayWhoIs{login: reader.TailnetLogin}
	server, err := sshd.New(sshd.Config{
		HostKeyPath: filepath.Join(dir, "host-key"), Store: db, Bus: bus, WhoIs: who,
		Git: struct{ sshd.GitTransport }{}, PTY: struct{ sshd.PTYAttacher }{}, Runs: struct{ sshd.RunController }{},
		ConnectionSignIn: signIns,
		ConnectionAccess: func(context.Context, domain.MemberID) bool { return true },
		Services:         sshd.Services{Connections: &sshd.ConnectionService{DB: db}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	const origin = "https://dashboard.example"
	server.SetTailnetDashboard(origin, nil)
	gateway, err := servergw.New(servergw.Config{SSH: server})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gateway.Close() })
	post := func(method string, params, result any, want int) {
		t.Helper()
		body, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, origin+"/api/v1/"+method, bytes.NewReader(body))
		req.RemoteAddr = "100.64.0.7:1234"
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		gateway.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s returned HTTP %d, want %d", method, rec.Code, want)
		}
		if result != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), result); err != nil {
				t.Fatal(err)
			}
		}
	}
	var first, second protocol.ConnectionCatalogResult
	post(protocol.MethodConnectionCatalog, protocol.ConnectionCatalogParams{}, &first, http.StatusOK)
	post(protocol.MethodConnectionCatalog, protocol.ConnectionCatalogParams{}, &second, http.StatusOK)
	if first.Tab == "" || second.Tab == "" || first.Tab == second.Tab {
		t.Fatal("expected distinct dashboard tabs")
	}
	var start, poll, finish protocol.ConnectionSignInResult
	post(protocol.MethodConnectionSignInStart, protocol.ConnectionSignInParams{
		ConnectionID: c.ID, Generation: c.Generation, Tab: first.Tab,
	}, &start, http.StatusOK)
	if start.Handle == "" || start.AuthorizationURL == "" {
		t.Fatal("expected a sign-in handle and authorization URL")
	}
	original := protocol.ConnectionSignInParams{Tab: first.Tab, Handle: start.Handle}
	post(protocol.MethodConnectionSignInFinish, original, &poll, http.StatusOK)
	if !poll.Pending {
		t.Fatal("expected pending sign-in until the browser returns")
	}

	redirect := httptest.NewRecorder()
	auth.ServeHTTP(redirect, httptest.NewRequest(http.MethodGet, start.AuthorizationURL, nil))
	if redirect.Code != http.StatusFound {
		t.Fatalf("authorization returned HTTP %d", redirect.Code)
	}
	callback := func(peer string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, redirect.Header().Get("Location"), nil)
		req.RemoteAddr = peer
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		gateway.ServeHTTP(rec, req)
		if rec.Code != want || rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("expected a private callback response with HTTP %d, got %d", want, rec.Code)
		}
	}
	const browser = "100.64.0.7:4321"
	callback("100.64.0.8:4321", http.StatusBadRequest)
	who.login = admin.TailnetLogin
	callback(browser, http.StatusBadRequest)
	who.login = reader.TailnetLogin
	callback(browser, http.StatusOK)
	callback(browser, http.StatusBadRequest)
	other := protocol.ConnectionSignInParams{Tab: second.Tab, Handle: start.Handle}
	post(protocol.MethodConnectionSignInFinish, other, nil, http.StatusConflict)
	if auth.Count(auth.Account, "authorization_code") != 0 {
		t.Fatal("expected the original tab to initiate the exchange")
	}
	post(protocol.MethodConnectionSignInFinish, original, &finish, http.StatusOK)
	post(protocol.MethodConnectionSignInFinish, original, nil, http.StatusConflict)
	if finish.Status != "active" || finish.Epoch == "" || auth.Count(auth.Account, "authorization_code") != 1 {
		t.Fatal("expected one completed sign-in")
	}
	member, err := db.GetConnectionMember(ctx, reader.ID, c.ID, c.Generation)
	if err != nil || member.State != "active" || member.Epoch != finish.Epoch {
		t.Fatalf("expected an active sign-in for the initiating member, got %q (%v)", member.State, err)
	}
}
