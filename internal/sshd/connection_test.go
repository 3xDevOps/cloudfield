package sshd

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/connection"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func connectionFixture(t *testing.T) (*testEnv, context.Context, domain.Connection, connection.Tool) {
	t.Helper()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	ctx := t.Context()
	devices, err := e.db.ListDevices(ctx, e.member.ID)
	if err != nil || len(devices) == 0 {
		t.Fatalf("devices: %v", err)
	}
	ctx = context.WithValue(ctx, connIdentityKey{}, connIdentity{member: e.member.ID, device: devices[0].ID})
	c, err := e.db.CreateConnection(ctx, e.member.ID, domain.ConnectionConfig{Label: "Catalog", Transport: "http", Endpoint: "https://catalog.example/mcp", AuthKind: "none"})
	if err != nil {
		t.Fatal(err)
	}
	tool := connection.Tool{Name: "find_book", InputSchema: json.RawMessage(`{"type":"object"}`)}
	descriptor, err := tool.Descriptor()
	if err != nil {
		t.Fatal(err)
	}
	tool.Pin = fmt.Sprintf("%x", sha256.Sum256(descriptor))
	service, err := connection.OpenSignIns(ctx, t.TempDir(), e.db, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	e.srv.cfg.ConnectionSignIn = service
	e.srv.cfg.ConnectionAccess = func(context.Context, domain.MemberID) bool { return true }
	e.srv.cfg.Services.Connections = &ConnectionService{DB: e.db, List: func(context.Context, domain.ConnectionMember, func(context.Context) error) ([]connection.Tool, error) {
		return []connection.Tool{tool}, nil
	}}
	return e, ctx, c, tool
}

func connectionRPC(t *testing.T, e *testEnv, ctx context.Context, actor domain.MemberID, method string, p any) (json.RawMessage, *protocol.Error) {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return e.srv.dispatch(ctx, actor, method, raw)
}

func TestConnectionSettingsRequireVerifiedPersonalOrigin(t *testing.T) {
	e, ctx, _, _ := connectionFixture(t)
	for _, unbound := range []context.Context{t.Context(), context.WithValue(ctx, connIdentityKey{}, connIdentity{member: e.member.ID}), context.WithValue(ctx, connIdentityKey{}, connIdentity{member: e.member.ID, connector: "test"})} {
		if _, err := connectionRPC(t, e, unbound, e.member.ID, "connection.catalog", struct{}{}); err == nil {
			t.Fatal("expected personal origin check")
		}
	}
	if _, err := connectionRPC(t, e, ctx, e.member.ID, "connection.catalog", struct{}{}); err != nil {
		t.Fatal(err)
	}
	id := ctx.Value(connIdentityKey{}).(connIdentity)
	dev, err := e.db.GetDevice(ctx, id.device)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.db.RevokeDevice(ctx, dev.ID, dev.Status); err != nil {
		t.Fatal(err)
	}
	if _, err := connectionRPC(t, e, ctx, e.member.ID, "connection.catalog", struct{}{}); err == nil {
		t.Fatal("expected active device check")
	}
}

func TestConnectionSettingsRequireAssistantUse(t *testing.T) {
	e, ctx, _, _ := connectionFixture(t)
	e.srv.cfg.ConnectionAccess = func(context.Context, domain.MemberID) bool { return false }
	for _, method := range []string{"catalog", "preview", "refresh", "add", "update", "review", "review.request", "review.withdraw"} {
		if _, err := connectionRPC(t, e, ctx, e.member.ID, "connection."+method, struct{}{}); err == nil || err.Code != protocol.CodeDenied || err.Message != "Turn on your Assistant to use Connections." {
			t.Errorf("%s: %v", method, err)
		}
	}
	if raw, err := connectionRPC(t, e, ctx, e.member.ID, "connection.catalog", map[string]bool{"removal_only": true}); err != nil || strings.Contains(string(raw), "catalog.example") {
		t.Fatalf("removal catalog %s: %v", raw, err)
	}
}

func TestConnectionMCPDetailsSeparateFromRecovery(t *testing.T) {
	for _, status := range []int{0, 503} {
		remote := &connection.Error{Stage: "list", StatusCode: status, Cause: connection.ErrInvalidList}
		perr := settingsFailure(remote)
		var data map[string]string
		if err := json.Unmarshal(perr.Data, &data); err != nil {
			t.Fatal(err)
		}
		if perr.Message != "Could not read the connection. Try again." || data["detail"] != perr.Message || data["diagnostic"] != remote.Error() || data["action"] != "refresh" {
			t.Fatalf("message %q, data %v", perr.Message, data)
		}
	}
}

func TestConnectionAuditUsesResolvedIDsOnly(t *testing.T) {
	e, ctx, c, _ := connectionFixture(t)
	ctx = context.WithValue(ctx, auditNoteKey{}, &auditNote{connectionID: c.ID})
	raw := json.RawMessage(`{"id":"synthetic","run_id":"synthetic","state":"synthetic","item":{"id":"synthetic"}}`)
	for _, method := range []string{"connection.signin.token", "connection.add", "connection.review"} {
		e.srv.auditCall(ctx, e.member.ID, method, raw, raw, invalidParams("synthetic"), false)
		entries, err := e.db.ListAudit(ctx, store.AuditQuery{Member: e.member.ID, Method: method, Limit: 1})
		if err != nil || len(entries) != 1 || entries[0].Target != c.ID || entries[0].Code != protocol.CodeInvalidParams {
			t.Fatalf("%s: %+v, %v", method, entries, err)
		}
	}
}

func TestConnectionPreviewBindsExactOAuthConfiguration(t *testing.T) {
	cfg := connection.OAuthConfig{Issuer: "https://auth.example", AuthorizationEndpoint: "https://auth.example/authorize", TokenEndpoint: "https://auth.example/token", RegistrationEndpoint: "https://auth.example/register", Scopes: []string{"list"}, ClientMode: "dynamic"}
	first := connectionDestination("https://catalog.example/mcp", "https://cloud.example/connection/callback", cfg)
	for _, change := range []func(*connection.OAuthConfig){
		func(c *connection.OAuthConfig) { c.Issuer += "/org" }, func(c *connection.OAuthConfig) { c.AuthorizationEndpoint += "/next" },
		func(c *connection.OAuthConfig) { c.TokenEndpoint += "/next" }, func(c *connection.OAuthConfig) { c.RegistrationEndpoint += "/next" },
		func(c *connection.OAuthConfig) { c.Scopes = []string{"write"} }, func(c *connection.OAuthConfig) { c.ClientMode = "registered" },
	} {
		other := cfg
		change(&other)
		if first.Digest == connectionDestination(first.Endpoint, first.Callback, other).Digest {
			t.Fatal("expected exact approval")
		}
	}
	if first.Digest == connectionDestination(first.Endpoint+"2", first.Callback, cfg).Digest || first.Digest == connectionDestination(first.Endpoint, first.Callback+"2", cfg).Digest {
		t.Fatal("expected resource and callback binding")
	}
}

func TestConnectionUpdateComparesGeneration(t *testing.T) {
	e, ctx, c, _ := connectionFixture(t)
	_, err := connectionRPC(t, e, ctx, e.member.ID, "connection.update", map[string]any{"id": c.ID, "generation": c.Generation + 1, "disabled": true})
	if err == nil || !strings.Contains(string(err.Data), "review_changes") {
		t.Fatalf("update: %v", err)
	}
	current, getErr := e.db.GetConnection(ctx, e.member.ID, c.ID)
	if getErr != nil || current.Disabled {
		t.Fatalf("current: %+v %v", current, getErr)
	}
}

func connectionReader(t *testing.T, e *testEnv, actor domain.MemberID, c domain.Connection, tool connection.Tool) (context.Context, map[string]any) {
	t.Helper()
	ctx := t.Context()
	devices, err := e.db.ListDevices(ctx, actor)
	if err != nil || len(devices) == 0 {
		t.Fatalf("device: %v", err)
	}
	ctx = context.WithValue(ctx, connIdentityKey{}, connIdentity{member: actor, device: devices[0].ID})
	m, err := e.db.SignInConnection(ctx, actor, c.ID, c.Generation, "", strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	m, err = e.db.ReplaceConnectionTools(ctx, actor, m, []domain.ConnectionTool{{Name: tool.Name, Pin: tool.Pin}})
	if err != nil {
		t.Fatal(err)
	}
	targets, err := e.db.ListConnectionTools(ctx, actor, m)
	if err != nil || len(targets) != 1 {
		t.Fatalf("targets: %+v, %v", targets, err)
	}
	return ctx, map[string]any{"id": c.ID, "generation": c.Generation, "epoch": m.Epoch, "name": tool.Name, "pin": tool.Pin, "tool_revision": targets[0].ToolRevision, "review_revision": 0}
}

func TestConnectionCatalogUsesOnlyCallersList(t *testing.T) {
	e, admin, c, tool := connectionFixture(t)
	_, reader := addMember(t, e, "reader", domain.RoleCollaborator, false)
	ctx, _ := connectionReader(t, e, reader.ID, c, tool)
	for _, test := range []struct {
		ctx   context.Context
		actor domain.MemberID
		want  bool
	}{{admin, e.member.ID, false}, {ctx, reader.ID, true}} {
		raw, err := connectionRPC(t, e, test.ctx, test.actor, "connection.catalog", map[string]any{"id": c.ID, "member_id": reader.ID})
		if err != nil || strings.Contains(string(raw), tool.Name) != test.want {
			t.Fatalf("%s: %s %v", test.actor, raw, err)
		}
	}
}

func TestConnectionReviewRechecksAdminAndExactDescriptor(t *testing.T) {
	for _, demote := range []bool{false, true} {
		e, _, c, tool := connectionFixture(t)
		ctx, p := connectionReader(t, e, e.member.ID, c, tool)
		p["class"] = "read"
		e.srv.cfg.Services.Connections.List = func(context.Context, domain.ConnectionMember, func(context.Context) error) ([]connection.Tool, error) {
			if demote {
				e.member.Role = domain.RoleCollaborator
				if err := e.db.UpdateMember(ctx, e.member); err != nil {
					t.Fatal(err)
				}
			} else {
				tool.Description = "second edition"
				data, _ := tool.Descriptor()
				tool.Pin = fmt.Sprintf("%x", sha256.Sum256(data))
			}
			return []connection.Tool{tool}, nil
		}
		_, err := connectionRPC(t, e, ctx, e.member.ID, "connection.review", p)
		if err == nil {
			t.Fatal("expected fresh decision")
		}
	}
}

func TestConnectionReviewWithoutReviewerAccount(t *testing.T) {
	e, admin, c, tool := connectionFixture(t)
	_, reader := addMember(t, e, "reader", domain.RoleCollaborator, false)
	ctx, p := connectionReader(t, e, reader.ID, c, tool)
	if _, err := connectionRPC(t, e, ctx, reader.ID, "connection.review.request", p); err == nil {
		t.Fatal("expected consent")
	}
	p["consent"] = true
	if _, err := connectionRPC(t, e, ctx, reader.ID, "connection.review.request", p); err != nil {
		t.Fatal(err)
	}
	requests, err := e.db.ListConnectionReviewRequests(ctx, e.member.ID)
	if err != nil || len(requests) != 1 {
		t.Fatalf("requests: %v, %v", requests, err)
	}
	e.srv.cfg.Services.Connections.List = func(context.Context, domain.ConnectionMember, func(context.Context) error) ([]connection.Tool, error) {
		t.Fatal("expected shared definition")
		return nil, nil
	}
	raw, perr := connectionRPC(t, e, admin, e.member.ID, "connection.catalog", map[string]string{"id": c.ID})
	if perr != nil || !strings.Contains(string(raw), tool.Name) || strings.Contains(string(raw), p["epoch"].(string)) {
		t.Fatalf("shared: %s, %v", raw, perr)
	}
	delete(p, "epoch")
	delete(p, "consent")
	p["request_id"] = requests[0].ID
	p["class"] = "read"
	if _, err := connectionRPC(t, e, admin, e.member.ID, "connection.review", p); err != nil {
		t.Fatal(err)
	}
}

func TestConnectionReviewNoReviewerOffersAlternative(t *testing.T) {
	e, _, c, tool := connectionFixture(t)
	_, reader := addMember(t, e, "reader", domain.RoleCollaborator, false)
	ctx, p := connectionReader(t, e, reader.ID, c, tool)
	p["consent"] = true
	e.srv.cfg.ConnectionAccess = func(_ context.Context, id domain.MemberID) bool { return id == reader.ID }
	_, err := connectionRPC(t, e, ctx, reader.ID, "connection.review.request", p)
	if err == nil || !strings.Contains(string(err.Data), "alternative") {
		t.Fatalf("expected another connection: %v", err)
	}
}

func TestConnectionSettingsRequireVerifiedDashboardTab(t *testing.T) {
	e, _, _, _ := connectionFixture(t)
	e.srv.cfg.WhoIs = &fakeWhoIs{}
	_, member := signInByTailnet(t, e, "reader", domain.RoleCollaborator, false)
	const origin = "https://cloud.example"
	e.srv.SetTailnetDashboard(origin, nil)
	ctx := WithConnectionDashboard(t.Context(), member.ID, "100.64.0.5:443", origin)
	raw, err := connectionRPC(t, e, ctx, member.ID, "connection.catalog", struct{}{})
	var catalog protocol.ConnectionCatalogResult
	if err != nil || json.Unmarshal(raw, &catalog) != nil || catalog.Tab == "" {
		t.Fatalf("catalog: %s %v", raw, err)
	}
	other := WithConnectionDashboard(t.Context(), member.ID, "100.64.0.6:443", origin)
	if _, err := connectionRPC(t, e, other, member.ID, "connection.catalog", map[string]string{"tab": catalog.Tab}); err == nil {
		t.Fatal("expected peer-bound tab")
	}
}

func TestConnectionCursorBindsMemberAndRevision(t *testing.T) {
	rows := make([]string, 51)
	first, cursor, err := connectionPage("reader", []any{"books", 1}, rows, "")
	if err != nil || len(first) != 50 || cursor == "" {
		t.Fatalf("first: %d %v", len(first), err)
	}
	tail, next, err := connectionPage("reader", []any{"books", 1}, rows, cursor)
	if err != nil || len(tail) != 1 || next != "" {
		t.Fatalf("tail: %d %v", len(tail), err)
	}
	if _, _, err := connectionPage("other", []any{"books", 1}, rows, cursor); err == nil {
		t.Fatal("expected personal cursor")
	}
	if _, _, err := connectionPage("reader", []any{"books", 2}, rows, cursor); err == nil {
		t.Fatal("expected revision-bound cursor")
	}
}

func TestConnectionRefreshInvalidatesPreviousList(t *testing.T) {
	e, _, c, tool := connectionFixture(t)
	ctx, p := connectionReader(t, e, e.member.ID, c, tool)
	e.srv.cfg.Services.Connections.List = func(context.Context, domain.ConnectionMember, func(context.Context) error) ([]connection.Tool, error) {
		return nil, &connection.Error{Stage: "list", StatusCode: 401, Cause: connection.ErrTransport}
	}
	_, perr := connectionRPC(t, e, ctx, e.member.ID, "connection.refresh", p)
	m, err := e.db.GetConnectionMember(ctx, e.member.ID, c.ID, c.Generation)
	if err != nil || m.State != "needs_signin" || perr == nil || !strings.Contains(string(perr.Data), "sign_in") {
		t.Fatalf("refresh: %+v %v %v", m, err, perr)
	}
}

func TestConnectionCatalogRechecksConsentAfterListing(t *testing.T) {
	e, _, c, tool := connectionFixture(t)
	_, reader := addMember(t, e, "reader", domain.RoleCollaborator, false)
	ctx, p := connectionReader(t, e, reader.ID, c, tool)
	p["consent"] = true
	if _, err := connectionRPC(t, e, ctx, reader.ID, "connection.review.request", p); err != nil {
		t.Fatal(err)
	}
	requests, err := e.db.ListOwnConnectionReviewRequests(ctx, reader.ID)
	if err != nil || len(requests) != 1 {
		t.Fatalf("requests: %v %v", requests, err)
	}
	admin, _ := connectionReader(t, e, e.member.ID, c, tool)
	e.srv.cfg.Services.Connections.List = func(context.Context, domain.ConnectionMember, func(context.Context) error) ([]connection.Tool, error) {
		if err := e.db.WithdrawConnectionReview(ctx, reader.ID, requests[0].ID); err != nil {
			t.Fatal(err)
		}
		return []connection.Tool{tool}, nil
	}
	raw, perr := connectionRPC(t, e, admin, e.member.ID, "connection.catalog", map[string]string{"id": c.ID})
	if perr != nil || strings.Contains(string(raw), requests[0].ID) {
		t.Fatalf("catalog: %s %v", raw, perr)
	}
}

func TestConnectionUpdateChangesOnlyNamedFields(t *testing.T) {
	e, ctx, c, _ := connectionFixture(t)
	_, perr := connectionRPC(t, e, ctx, e.member.ID, "connection.update", map[string]any{"id": c.ID, "generation": c.Generation, "label": "Books"})
	if perr != nil {
		t.Fatal(perr)
	}
	updated, err := e.db.GetConnection(ctx, e.member.ID, c.ID)
	if err != nil || updated.Endpoint != c.Endpoint || updated.Generation != c.Generation+1 || updated.Label != "Books" {
		t.Fatalf("update: %+v %v", updated, err)
	}
}

func TestConnectionPreviewAcceptsOnlyPublicFields(t *testing.T) {
	e, ctx, _, _ := connectionFixture(t)
	_, perr := connectionRPC(t, e, ctx, e.member.ID, "connection.preview", map[string]string{"endpoint": "https://catalog.example/mcp", "client_secret": "synthetic"})
	if perr == nil || perr.Code != protocol.CodeInvalidParams || strings.Contains(perr.Message, "synthetic") {
		t.Fatalf("preview: %v", perr)
	}
}

func TestConnectionCatalogKeepsWithdrawalDuringRefresh(t *testing.T) {
	e, _, c, tool := connectionFixture(t)
	_, reader := addMember(t, e, "reader", domain.RoleCollaborator, false)
	ctx, p := connectionReader(t, e, reader.ID, c, tool)
	p["consent"] = true
	if _, err := connectionRPC(t, e, ctx, reader.ID, "connection.review.request", p); err != nil {
		t.Fatal(err)
	}
	e.srv.cfg.Services.Connections.List = func(context.Context, domain.ConnectionMember, func(context.Context) error) ([]connection.Tool, error) {
		return nil, connection.ErrTransport
	}
	if _, err := connectionRPC(t, e, ctx, reader.ID, "connection.refresh", p); err == nil {
		t.Fatal("expected refresh error")
	}
	if raw, err := connectionRPC(t, e, ctx, reader.ID, "connection.catalog", struct{}{}); err != nil || !strings.Contains(string(raw), c.ID) {
		t.Fatalf("catalog %s %v", raw, err)
	}
	raw, perr := connectionRPC(t, e, ctx, reader.ID, "connection.catalog", map[string]string{"id": c.ID})
	var out protocol.ConnectionCatalogResult
	if perr != nil || json.Unmarshal(raw, &out) != nil || len(out.Tools) != 1 || out.Tools[0].RequestID == "" || out.Tools[0].Shared {
		t.Fatalf("own request %s %v", raw, perr)
	}
	p["request_id"] = out.Tools[0].RequestID
	if _, err := connectionRPC(t, e, ctx, reader.ID, "connection.review.withdraw", p); err != nil {
		t.Fatal(err)
	}
}

type unavailableImages struct{}

func (unavailableImages) Images(context.Context, *domain.Member) ([]string, error) {
	return nil, fmt.Errorf("synthetic image failure")
}
func (unavailableImages) CheckImage(context.Context, *domain.Member, string) error {
	return fmt.Errorf("synthetic image failure")
}

func TestConnectionCatalogKeepsHTTPIndependentOfImages(t *testing.T) {
	e, ctx, c, _ := connectionFixture(t)
	e.srv.cfg.Services.Connections.Images = unavailableImages{}
	raw, err := connectionRPC(t, e, ctx, e.member.ID, "connection.catalog", struct{}{})
	var out protocol.ConnectionCatalogResult
	if err != nil || json.Unmarshal(raw, &out) != nil || len(out.Connections) != 1 || out.Connections[0].Endpoint != c.Endpoint || out.ImageError == nil || out.ImageError.Message != "Could not read the connection. Try again." || out.ImageError.Code != protocol.CodeUnavailable || strings.Contains(string(raw), "synthetic") {
		t.Fatalf("catalog %s %v", raw, err)
	}
}

func TestConnectionSettingsReserveConfigurationForSuperAdmins(t *testing.T) {
	e, _, c, tool := connectionFixture(t)
	_, member := addMember(t, e, "Sam", domain.RoleAdmin, false)
	ctx, p := connectionReader(t, e, member.ID, c, tool)
	for _, method := range []string{"connection.preview", "connection.add", "connection.update", "connection.review"} {
		if _, err := connectionRPC(t, e, ctx, member.ID, method, p); err == nil || err.Code != protocol.CodeDenied {
			t.Fatalf("%s: %v", method, err)
		}
	}
}

func TestConnectionCatalogSurvivesInterruptedOAuthSave(t *testing.T) {
	e, ctx, healthy, _ := connectionFixture(t)
	c, err := e.db.CreateConnection(ctx, e.member.ID, domain.ConnectionConfig{
		Label: "Tracker", Endpoint: "https://tracker.example/mcp", Transport: "http",
		AuthKind: "oauth", OAuthMode: "dynamic", OAuthDigest: strings.Repeat("a", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.srv.cfg.ConnectionSignIn.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := connection.OpenSignIns(ctx, t.TempDir(), e.db, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	e.srv.cfg.ConnectionSignIn = s
	for _, disabled := range []bool{false, true} {
		raw, perr := connectionRPC(t, e, ctx, e.member.ID, "connection.catalog", struct{}{})
		var catalog protocol.ConnectionCatalogResult
		if perr != nil || json.Unmarshal(raw, &catalog) != nil || len(catalog.Connections) != 2 {
			t.Fatalf("catalog %s %v", raw, perr)
		}
		for _, row := range catalog.Connections {
			if row.ConfigurationRequired != (row.ID == c.ID) || row.Disabled != (row.ID == c.ID && disabled) || row.ID != c.ID && row.ID != healthy.ID {
				t.Fatalf("row %+v", row)
			}
		}
		if !disabled {
			if _, perr := connectionRPC(t, e, ctx, e.member.ID, "connection.signin.start", map[string]any{"connection_id": c.ID, "generation": c.Generation, "port": 45987}); perr == nil {
				t.Fatal("expected configuration check")
			}
			if _, perr := connectionRPC(t, e, ctx, e.member.ID, "connection.update", map[string]any{"id": c.ID, "generation": c.Generation, "disabled": true}); perr != nil {
				t.Fatal(perr)
			}
		}
	}
}

func TestConnectionReviewShowsExactSchemaNumbers(t *testing.T) {
	const schema = `{"type":"integer","const":9007199254740993}`
	raw, err := json.Marshal(connectionDefinition(domain.ConnectionTarget{Name: "read"}, connection.Tool{
		InputSchema: json.RawMessage(schema), OutputSchema: json.RawMessage(schema), Annotations: json.RawMessage(schema),
	}))
	var got map[string]any
	if err != nil || json.Unmarshal(raw, &got) != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"input_schema_text", "output_schema_text", "annotations_text"} {
		if got[name] != schema {
			t.Fatalf("%s: %v", name, got[name])
		}
	}
}

func TestConnectionTabsAreBoundedPerMember(t *testing.T) {
	e, _, _, _ := connectionFixture(t)
	e.srv.cfg.WhoIs = &fakeWhoIs{}
	_, member := signInByTailnet(t, e, "reader", domain.RoleCollaborator, false)
	const origin = "https://cloud.example"
	e.srv.SetTailnetDashboard(origin, nil)
	ctx := WithConnectionDashboard(t.Context(), member.ID, "100.64.0.5:443", origin)
	e.srv.cfg.ConnectionAccess = func(context.Context, domain.MemberID) bool { return false }
	if _, perr := connectionRPC(t, e, ctx, member.ID, "connection.catalog", struct{}{}); perr == nil || len(e.srv.connectionTabs) != 0 {
		t.Fatal("expected access check before opening tab")
	}
	e.srv.cfg.ConnectionAccess = func(context.Context, domain.MemberID) bool { return true }
	e.srv.connectionTabs = map[string]connectionTab{"other": {person: connection.Person{Member: e.member.ID}, expires: time.Now().Add(time.Minute)}}
	var first, last string
	for i := 0; i <= 32; i++ {
		person, perr := e.srv.connectionPerson(ctx, member.ID, "", true)
		if perr != nil {
			t.Fatal(perr)
		}
		if i == 0 {
			first = person.Tab
		}
		last = person.Tab
	}
	if _, ok := e.srv.connectionTabs["other"]; !ok || len(e.srv.connectionTabs) != 33 {
		t.Fatal("expected independent tab budgets")
	}
	if _, perr := e.srv.connectionPerson(ctx, member.ID, first, false); perr == nil {
		t.Fatal("expected oldest tab to expire")
	}
	if _, perr := e.srv.connectionPerson(ctx, member.ID, last, false); perr != nil {
		t.Fatal(perr)
	}
}

func TestConnectionSettingsEntryResolvesCurrentReview(t *testing.T) {
	e, admin, c, tool := connectionFixture(t)
	_, reader := addMember(t, e, "reader", domain.RoleCollaborator, false)
	ctx, p := connectionReader(t, e, reader.ID, c, tool)
	p["consent"] = true
	if _, err := connectionRPC(t, e, ctx, reader.ID, "connection.review.request", p); err != nil {
		t.Fatal(err)
	}
	requests, err := e.db.ListConnectionReviewRequests(ctx, e.member.ID)
	if err != nil || len(requests) != 1 {
		t.Fatal(requests, err)
	}
	id := requests[0].ID
	check := func(ctx context.Context, actor domain.MemberID, want bool) {
		t.Helper()
		raw, perr := connectionRPC(t, e, ctx, actor, "connection.catalog", map[string]string{"entry": id})
		var catalog protocol.ConnectionCatalogResult
		if perr != nil || json.Unmarshal(raw, &catalog) != nil || (catalog.Target != nil) != want {
			t.Fatal(string(raw), perr)
		}
		if want && (catalog.Target.ConnectionID != c.ID || catalog.Target.RequestID != id || catalog.Target.Action != "review") {
			t.Fatal(catalog.Target)
		}
	}
	check(admin, e.member.ID, true)
	check(ctx, reader.ID, false)
	if err := e.db.WithdrawConnectionReview(ctx, reader.ID, id); err != nil {
		t.Fatal(err)
	}
	check(admin, e.member.ID, false)
}

func TestConnectionsOffForEveryRole(t *testing.T) {
	e := newTestEnv(t, nil)
	for _, role := range []domain.Role{domain.RoleViewer, domain.RoleCollaborator, domain.RoleAdmin, domain.RoleSuperAdmin} {
		t.Run(string(role), func(t *testing.T) {
			_, m := addMember(t, e, string(role), role, false)
			ctx := t.Context()
			devices, err := e.db.ListDevices(ctx, m.ID)
			if err != nil || len(devices) == 0 {
				t.Fatalf("devices: %v", err)
			}
			ctx = context.WithValue(ctx, connIdentityKey{}, connIdentity{member: m.ID, device: devices[0].ID})
			info, perr := e.srv.serverInfo(ctx, m.ID, nil)
			if perr != nil || slices.Contains(info.(protocol.ServerInfoResult).Features, "assistant-connections") {
				t.Fatalf("expected connections off for %s: %v", role, perr)
			}
			for method := range methodHandlers {
				if !strings.HasPrefix(method, "connection.") {
					continue
				}
				if _, perr := connectionRPC(t, e, ctx, m.ID, method, struct{}{}); perr == nil || perr.Code != protocol.CodeMethodNotFound {
					t.Errorf("expected inactive %s for %s, got %v", method, role, perr)
				}
			}
		})
	}
}

func TestConnectionChangesRecordTheCallingSurface(t *testing.T) {
	e, device, c, _ := connectionFixture(t)
	e.srv.cfg.WhoIs = &fakeWhoIs{}
	_, admin := signInByTailnet(t, e, "owner", domain.RoleSuperAdmin, false)
	const origin = "https://cloud.example"
	e.srv.SetTailnetDashboard(origin, nil)
	web := WithConnectionDashboard(t.Context(), admin.ID, "100.64.0.5:443", origin)
	raw, perr := connectionRPC(t, e, web, admin.ID, "connection.catalog", struct{}{})
	var catalog protocol.ConnectionCatalogResult
	if perr != nil || json.Unmarshal(raw, &catalog) != nil || catalog.Tab == "" {
		t.Fatalf("catalog: %s %v", raw, perr)
	}
	for _, tc := range []struct {
		ctx      context.Context
		member   domain.MemberID
		tab, via string
	}{{web, admin.ID, catalog.Tab, ViaDashboard}, {device, e.member.ID, "", ViaCLI}} {
		params := map[string]any{"id": c.ID, "generation": c.Generation, "label": tc.via, "tab": tc.tab}
		if _, err := connectionRPC(t, e, tc.ctx, tc.member, "connection.update", params); err != nil {
			t.Fatal(err)
		}
		c.Generation++
		entries, err := e.db.ListAudit(tc.ctx, store.AuditQuery{Member: tc.member, Method: "connection.update", Limit: 2})
		if err != nil || len(entries) != 1 || entries[0].Via != tc.via || entries[0].Target != fmt.Sprintf("%s/%d", c.ID, c.Generation) {
			t.Fatalf("expected one %s decision, got %+v, %v", tc.via, entries, err)
		}
	}
}

func TestConnectionRefreshRetainsPersonalReviewOnTransientFailure(t *testing.T) {
	e, _, c, tool := connectionFixture(t)
	_, reader := addMember(t, e, "reader", domain.RoleCollaborator, false)
	ctx, p := connectionReader(t, e, reader.ID, c, tool)
	p["consent"] = true
	if _, err := connectionRPC(t, e, ctx, reader.ID, "connection.review.request", p); err != nil {
		t.Fatal(err)
	}
	before, err := e.db.GetConnectionMember(ctx, reader.ID, c.ID, c.Generation)
	if err != nil {
		t.Fatal(err)
	}
	list := e.srv.cfg.Services.Connections.List
	for _, failure := range []error{
		&connection.Error{Stage: "list", StatusCode: 401, Cause: &connection.AuthError{Operation: "refresh", StatusCode: 503, Code: "temporarily_unavailable"}},
		context.Canceled, context.DeadlineExceeded,
	} {
		e.srv.cfg.Services.Connections.List = func(context.Context, domain.ConnectionMember, func(context.Context) error) ([]connection.Tool, error) {
			return nil, failure
		}
		if _, perr := connectionRPC(t, e, ctx, reader.ID, "connection.refresh", p); perr == nil || strings.Contains(string(perr.Data), "sign_in") {
			t.Fatalf("expected refresh retry, got %v", perr)
		}
		got, err := e.db.GetConnectionMember(ctx, reader.ID, c.ID, c.Generation)
		requests, listErr := e.db.ListOwnConnectionReviewRequests(ctx, reader.ID)
		if err != nil || got.State != "active" || got.Epoch != before.Epoch || listErr != nil || len(requests) != 1 {
			t.Fatalf("expected same epoch and request, got %+v, %v, %v", got, err, listErr)
		}
	}
	e.srv.cfg.Services.Connections.List = list
	if _, perr := connectionRPC(t, e, ctx, reader.ID, "connection.refresh", p); perr != nil {
		t.Fatal(perr)
	}
}

func TestConnectionReviewFollowsResourceAccess(t *testing.T) {
	for _, tc := range []struct {
		name, operation  string
		resource, status int
		state            string
	}{
		{"sign-in required", "request", 401, 401, "needs_signin"},
		{"permission required", "request", 403, 403, "active"},
		{"refresh pending", "refresh", 401, 503, "active"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, c, tool := connectionFixture(t)
			_, reader := addMember(t, e, "reader", domain.RoleCollaborator, false)
			ctx, p := connectionReader(t, e, reader.ID, c, tool)
			p["consent"] = true
			if _, err := connectionRPC(t, e, ctx, reader.ID, "connection.review.request", p); err != nil {
				t.Fatal(err)
			}
			e.srv.cfg.Services.Connections.List = func(context.Context, domain.ConnectionMember, func(context.Context) error) ([]connection.Tool, error) {
				return nil, &connection.Error{Stage: "list", StatusCode: tc.resource, Cause: &connection.AuthError{Operation: tc.operation, StatusCode: tc.status}}
			}
			if _, err := connectionRPC(t, e, ctx, reader.ID, "connection.refresh", p); err == nil {
				t.Fatal("expected refusal")
			}
			got, err := e.db.GetConnectionMember(ctx, reader.ID, c.ID, c.Generation)
			if err != nil || got.State != tc.state || !got.ListedAt.IsZero() {
				t.Fatalf("expected %s and an unlisted catalog, got %+v %v", tc.state, got, err)
			}
			if open, err := e.db.ListConnectionReviewRequests(ctx, e.member.ID); err != nil || len(open) != 0 {
				t.Fatalf("expected no available decisions, got %d, %v", len(open), err)
			}
			if tc.state != "active" {
				return
			}
			raw, perr := connectionRPC(t, e, ctx, reader.ID, "connection.catalog", map[string]string{"id": c.ID})
			var out protocol.ConnectionCatalogResult
			if perr != nil || json.Unmarshal(raw, &out) != nil || len(out.Tools) != 1 || out.Tools[0].RequestID == "" {
				t.Fatalf("expected personal withdrawal, got %s %v", raw, perr)
			}
			p["request_id"] = out.Tools[0].RequestID
			if _, err := connectionRPC(t, e, ctx, reader.ID, "connection.review.withdraw", p); err != nil {
				t.Fatal(err)
			}
		})
	}
}
