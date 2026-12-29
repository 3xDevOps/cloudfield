package connection_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/connection"
	"github.com/cloudfield-ai/cloudfield/internal/connection/connectiontest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/servergw"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

type gatewayRuns struct{ sshd.RunController }

func (gatewayRuns) LoginUsageUnknown(context.Context, domain.MemberID, domain.Account, string) (bool, error) {
	return false, nil
}

type gatewayWhoIs struct{ login string }

func (who *gatewayWhoIs) WhoIs(context.Context, string) (sshd.WhoIsIdentity, error) {
	return sshd.WhoIsIdentity{Login: who.login, NodeID: "test-node"}, nil
}

type oauthGateway struct {
	db            *store.DB
	admin, reader domain.Member
	signIns       *connection.SignIns
	auth          *connectiontest.OAuth
	tracker       *connectiontest.Tracker
	who           *gatewayWhoIs
	gateway       *servergw.Gateway
	post          func(string, any, any, int)
}

func newOAuthGateway(t *testing.T, methods ...string) oauthGateway {
	t.Helper()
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
		if err = db.CreateMember(ctx, member); err != nil {
			t.Fatal(err)
		}
	}
	signIns, err := connection.OpenSignIns(ctx, dir, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = signIns.Close() })
	auth, tracker := connection.UseGatewayOAuthFake(t, signIns, methods)
	bus, err := events.NewInProc(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	who := &gatewayWhoIs{login: reader.TailnetLogin}
	server, err := sshd.New(sshd.Config{
		HostKeyPath: filepath.Join(dir, "host-key"), Store: db, Bus: bus, WhoIs: who,
		Git: struct{ sshd.GitTransport }{}, PTY: struct{ sshd.PTYAttacher }{}, Runs: gatewayRuns{},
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
	return oauthGateway{db, admin, reader, signIns, auth, tracker, who, gateway, post}
}

func TestConnectionHTTPSReturnThroughGateway(t *testing.T) {
	g := newOAuthGateway(t, "none")
	ctx, admin, reader, db, who := t.Context(), g.admin, g.reader, g.db, g.who
	auth, post, gateway := g.auth, g.post, g.gateway
	options, err := g.signIns.Discover(ctx, auth.Resource, connection.OAuthConfig{ClientMode: "dynamic", Scopes: []string{"read"}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := g.signIns.Configure(ctx, auth.Resource, options, "", false, func() (domain.Connection, error) {
		return db.CreateConnection(ctx, admin.ID, domain.ConnectionConfig{
			Label: "Tracker", Transport: "http", Endpoint: auth.Resource,
			AuthKind: "oauth", OAuthMode: options.ClientMode, OAuthDigest: connection.OAuthDigest(options),
		})
	})
	if err != nil {
		t.Fatal(err)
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
	t.Run("audit resolves the sign-in attempt", func(t *testing.T) {
		post(protocol.MethodConnectionSignInCancel, protocol.ConnectionSignInParams{
			Tab: first.Tab, Handle: start.Handle, ConnectionID: "other",
		}, nil, http.StatusOK)
		for _, method := range []string{protocol.MethodConnectionSignInStart, protocol.MethodConnectionSignInCancel} {
			entries, auditErr := db.ListAudit(ctx, store.AuditQuery{Member: reader.ID, Method: method, Limit: 1})
			if auditErr != nil || len(entries) != 1 || entries[0].Target != c.ID {
				t.Fatalf("%s: %v %v", method, entries, auditErr)
			}
		}
	})
	post(protocol.MethodConnectionSignInStart, protocol.ConnectionSignInParams{
		ConnectionID: c.ID, Generation: c.Generation, Tab: first.Tab,
	}, &start, http.StatusOK)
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

func (g oauthGateway) preview(t *testing.T, method string) protocol.ConnectionConfigParams {
	t.Helper()
	g.who.login = g.admin.TailnetLogin
	var catalog protocol.ConnectionCatalogResult
	g.post(protocol.MethodConnectionCatalog, protocol.ConnectionCatalogParams{}, &catalog, http.StatusOK)
	p := protocol.ConnectionPreviewParams{
		ConnectionBinding: protocol.ConnectionBinding{Tab: catalog.Tab},
		Endpoint:          g.auth.Resource, OAuthMode: "dynamic", Scopes: []string{"read"},
	}
	if method != "" {
		p.OAuthMode, p.ClientID, p.AuthMethod = "registered", "catalog", method
	}
	var dest protocol.ConnectionDestination
	g.post(protocol.MethodConnectionPreview, p, &dest, http.StatusOK)
	if dest.Digest == "" || dest.Endpoint != p.Endpoint || dest.Issuer != g.auth.BaseURL || !slices.Equal(dest.Scopes, p.Scopes) {
		t.Fatal("expected exact discovery preview")
	}
	return protocol.ConnectionConfigParams{
		ConnectionPreviewParams: p, Digest: dest.Digest,
		Label: "Catalog", Transport: "http", AuthKind: "oauth",
	}
}

func (g oauthGateway) saved(t *testing.T, p protocol.ConnectionConfigParams) protocol.ConnectionRow {
	t.Helper()
	var catalog protocol.ConnectionCatalogResult
	g.post(protocol.MethodConnectionCatalog, protocol.ConnectionCatalogParams{ConnectionBinding: p.ConnectionBinding}, &catalog, http.StatusOK)
	if len(catalog.Connections) != 1 {
		t.Fatalf("expected one connection, got %d", len(catalog.Connections))
	}
	row := catalog.Connections[0]
	if row.Destination == nil || row.Destination.Digest != p.Digest || !slices.Equal(row.Destination.Scopes, p.Scopes) ||
		row.OAuthMode != p.OAuthMode || row.ClientID != p.ClientID || row.HasClientSecret != (p.ClientSecret != "") ||
		p.OAuthMode == "registered" && row.AuthMethod != p.AuthMethod {
		t.Fatal("expected the approved OAuth configuration")
	}
	return row
}

func TestConnectionRegisteredPreviewThroughSave(t *testing.T) {
	for _, method := range []string{"none", "client_secret_basic", "client_secret_post"} {
		t.Run(method, func(t *testing.T) {
			methods := []string{method}
			if method == "client_secret_basic" {
				methods = append(methods, "client_secret_post")
			}
			g := newOAuthGateway(t, methods...)
			p := g.preview(t, method)
			g.post(protocol.MethodConnectionPreview, protocol.ConnectionConfigParams{
				ConnectionPreviewParams: p.ConnectionPreviewParams, ClientSecret: "synthetic",
			}, nil, http.StatusBadRequest)
			if method != "none" {
				p.ClientSecret = "synthetic"
			}
			other := p
			other.ClientID = "another-client"
			g.post(protocol.MethodConnectionAdd, other, nil, http.StatusConflict)
			if method == "client_secret_basic" {
				other = p
				other.AuthMethod = "client_secret_post"
				g.post(protocol.MethodConnectionAdd, other, nil, http.StatusConflict)
			}
			g.post(protocol.MethodConnectionAdd, p, nil, http.StatusOK)
			g.saved(t, p)
		})
	}
}

func TestConnectionUpdateRequiresSecretForConfidentialClient(t *testing.T) {
	g := newOAuthGateway(t, "none", "client_secret_post")
	p := g.preview(t, "client_secret_post")
	p.ClientSecret = "synthetic"
	g.post(protocol.MethodConnectionAdd, p, nil, http.StatusOK)
	before := g.saved(t, p)
	edit := p
	edit.ID, edit.Generation, edit.ClientSecret = before.ID, before.Generation, ""
	g.post(protocol.MethodConnectionUpdate, edit, nil, http.StatusBadRequest)
	edit.AuthMethod = "none"
	g.post(protocol.MethodConnectionUpdate, edit, nil, http.StatusConflict)
	if after := g.saved(t, p); after.Generation != before.Generation {
		t.Fatal("expected original configuration generation")
	}
	public := g.preview(t, "none")
	public.ID, public.Generation = before.ID, before.Generation
	g.post(protocol.MethodConnectionUpdate, public, nil, http.StatusOK)
	g.saved(t, public)
}

func TestConnectionSettingsApprovesRequestedScopes(t *testing.T) {
	g := newOAuthGateway(t, "none")
	p := g.preview(t, "")
	other := p
	other.Scopes = []string{"write"}
	g.post(protocol.MethodConnectionAdd, other, nil, http.StatusConflict)
	other.Scopes = []string{"admin"}
	g.post(protocol.MethodConnectionPreview, other.ConnectionPreviewParams, nil, http.StatusConflict)
	g.post(protocol.MethodConnectionAdd, p, nil, http.StatusOK)
	row := g.saved(t, p)
	params := g.authorize(t, row, p.Tab)
	var finish protocol.ConnectionSignInResult
	g.post(protocol.MethodConnectionSignInFinish, params, &finish, http.StatusOK)
	if finish.Status != "active" || g.auth.Count(g.auth.Account, "authorization_code") != 1 {
		t.Fatal("expected a completed scoped exchange")
	}
}

func (g oauthGateway) authorize(t *testing.T, row protocol.ConnectionRow, tab string) protocol.ConnectionSignInParams {
	t.Helper()
	var start protocol.ConnectionSignInResult
	g.post(protocol.MethodConnectionSignInStart, protocol.ConnectionSignInParams{
		ConnectionID: row.ID, Generation: row.Generation, Tab: tab,
	}, &start, http.StatusOK)
	req := httptest.NewRequest(http.MethodGet, start.AuthorizationURL, nil)
	if req.URL.Query().Get("scope") != "read" {
		t.Fatal("expected approved authorization scope")
	}
	redirect := httptest.NewRecorder()
	g.auth.ServeHTTP(redirect, req)
	if redirect.Code != http.StatusFound {
		t.Fatalf("authorization returned HTTP %d", redirect.Code)
	}
	callback := httptest.NewRequest(http.MethodGet, redirect.Header().Get("Location"), nil)
	callback.RemoteAddr = "100.64.0.7:4321"
	callback.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	g.gateway.ServeHTTP(rec, callback)
	if rec.Code != http.StatusOK {
		t.Fatalf("callback returned HTTP %d", rec.Code)
	}
	return protocol.ConnectionSignInParams{Tab: tab, Handle: start.Handle}
}

func TestConnectionFinishAuditKeepsTargetOnProbeFailure(t *testing.T) {
	g := newOAuthGateway(t, "none")
	g.tracker.FailPage = 1
	p := g.preview(t, "")
	g.post(protocol.MethodConnectionAdd, p, nil, http.StatusOK)
	row := g.saved(t, p)
	params := g.authorize(t, row, p.Tab)
	params.ConnectionID = "other"
	g.post(protocol.MethodConnectionSignInFinish, params, nil, http.StatusConflict)
	if g.auth.Count(g.auth.Account, "authorization_code") != 1 || g.tracker.Count(g.auth.Account, "tools/list") != 1 {
		t.Fatal("expected one exchange and one probe")
	}
	entries, err := g.db.ListAudit(t.Context(), store.AuditQuery{Member: g.admin.ID, Method: protocol.MethodConnectionSignInFinish, Limit: 1})
	if err != nil || len(entries) != 1 || entries[0].Target != row.ID || entries[0].Code != protocol.CodeInvalidState {
		t.Fatalf("finish audit: %v, %v", entries, err)
	}
}
