package connector

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/oauth2"
	"golang.org/x/time/rate"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeagent "github.com/cloudfield-ai/cloudfield/internal/edge/agent"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// TestConnectorEndToEnd drives the real handler over HTTP with go-sdk's
// MCP and OAuth client, against a real sshd.Server and store: discovery
// from a 401, a client_id metadata document the test serves, an untrusted
// client, the consent page with a wrong and then the right pairing code,
// the PKCE token exchange, the tool list and calls, refresh rotation,
// connector.revoke, a refresh token presented again within a minute of
// its rotation and later, and a revoked minting device.
func TestConnectorEndToEnd(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()

	status, header, body := e.bearer("")
	metadata := e.origin + "/.well-known/oauth-protected-resource" + strings.TrimPrefix(e.base, e.origin)
	if status != http.StatusUnauthorized || !strings.Contains(header.Get("WWW-Authenticate"), `resource_metadata="`+metadata+`"`) {
		t.Fatalf("no token = %d %q %s, want 401 naming %s", status, header.Get("WWW-Authenticate"), body, metadata)
	}
	var asm map[string]any
	getJSON(t, e.origin+"/.well-known/oauth-authorization-server"+strings.TrimPrefix(e.base, e.origin), &asm)
	if _, ok := asm["jwks_uri"]; ok || asm["issuer"] != e.base || fmt.Sprint(asm["code_challenge_methods_supported"]) != "[S256]" ||
		asm["client_id_metadata_document_supported"] != true || asm["registration_endpoint"] != nil {
		t.Fatalf("authorization server metadata = %v", asm)
	}

	e.edge.version.Store(1)
	if err := e.device.Call(protocol.MethodConnectorCode, struct{}{}, nil); err == nil || !strings.Contains(err.Error(), "speaks edge protocol 1") {
		t.Fatalf("connector.code through a version-1 edge = %v", err)
	}
	e.edge.version.Store(2)

	authorize := func(clientID string) string {
		return e.base + "/authorize?" + url.Values{"response_type": {"code"}, "client_id": {clientID},
			"redirect_uri": {e.redirect}, "code_challenge": {oauth2.S256ChallengeFromVerifier(oauth2.GenerateVerifier())},
			"code_challenge_method": {"S256"}, "resource": {e.base}}.Encode()
	}
	resp, err := http.Get(authorize("https://evil.example/client.json"))
	if err != nil {
		t.Fatal(err)
	}
	if page, _ := readBody(resp); resp.StatusCode != http.StatusBadRequest || !strings.Contains(page, "This server does not accept MCP client metadata from evil.example.") {
		t.Fatalf("untrusted client = %d %s", resp.StatusCode, page)
	}
	granted, err := e.consent(authorize(e.clientID), e.mintCode(t), allScopes)
	if err != nil {
		t.Fatal(err)
	}
	if wrong := e.tokenRequest(t, url.Values{"grant_type": {"authorization_code"}, "client_id": {e.clientID}, "code": {granted.Code},
		"redirect_uri": {e.redirect}, "code_verifier": {oauth2.GenerateVerifier()}, "resource": {e.base}}, http.StatusBadRequest); wrong.Error != "invalid_grant" {
		t.Fatalf("exchange with the wrong code_verifier = %+v", wrong)
	}

	first := e.connect(t, allScopes...)
	// Clients may keep only the first 512 characters of the instructions.
	got := first.session.InitializeResult().Instructions
	if len(got) > 512 {
		t.Errorf("the instructions are %d characters, over 512: %q", len(got), got)
	}
	for _, want := range []string{"cloudfield_launch_options", "cloudfield_get_session", "cloudfield_list_sessions query", "cloudfield_message_session", "cloudfield_needs_attention", "untrusted", "not questions", "every must-not", "no added scope", "Assumption:"} {
		if !strings.Contains(got, want) {
			t.Errorf("the instructions lack %q: %q", want, got)
		}
	}
	var names []string
	for tool, err := range first.session.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, tool.Name)
		a := tool.Annotations
		if a == nil || a.DestructiveHint == nil || a.OpenWorldHint == nil || tool.Title == "" || strings.Contains(tool.Description, "tier") {
			t.Errorf("%s: annotations %+v, title %q, description %q; want explicit hints and a title", tool.Name, a, tool.Title, tool.Description)
		}
	}
	slices.Sort(names)
	if want := sorted(readTools, writeTools, controlTools); !slices.Equal(names, want) {
		t.Fatalf("tools = %v, want %v", names, want)
	}
	if out := e.callTool(t, first.session, "cloudfield_list_workspaces", nil); !strings.Contains(out, string(e.ws.ID)) {
		t.Fatalf("cloudfield_list_workspaces = %s", out)
	}
	e.callTool(t, first.session, "cloudfield_launch_session", map[string]any{"workspace_id": e.ws.ID, "harness": "claude", "task": "fix the flaky test"})
	if got := e.runs.launches(); !slices.Equal(got, []string{string(e.ws.ID) + " claude fix the flaky test via Test client"}) {
		t.Fatalf("launches = %v", got)
	}

	var list protocol.ConnectorListResult
	if err := e.admin.Call(protocol.MethodConnectorList, struct{}{}, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Connectors) != 1 || list.Connectors[0].DeviceID != string(e.deviceID) || list.Connectors[0].RedirectHost != e.clientHost ||
		list.Connectors[0].ClientName != "Test client" || list.Connectors[0].LastUsedAt == "" ||
		!slices.Equal(list.Connectors[0].Scopes, []string{"read", "write", "control"}) {
		t.Fatalf("connector.list = %+v", list)
	}

	rotated := e.refresh(t, first, first.token.RefreshToken, http.StatusOK)
	if rotated.RefreshToken == first.token.RefreshToken || rotated.AccessToken == first.token.AccessToken {
		t.Fatalf("refresh did not rotate: %+v", rotated)
	}
	if status, _, body := e.bearer(first.token.AccessToken); status != http.StatusUnauthorized {
		t.Fatalf("the access token refresh replaced = %d %s", status, body)
	}
	live := e.session(t, rotated.AccessToken)
	if err := e.admin.Call(protocol.MethodConnectorRevoke, protocol.ConnectorRevokeParams{ConnectorID: list.Connectors[0].ID}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := live.ListTools(ctx, nil); err == nil {
		t.Fatal("a revoked connector still lists tools")
	}

	second := e.connect(t, allScopes...)
	next := e.refresh(t, second, second.token.RefreshToken, http.StatusOK)
	if raced := e.refresh(t, second, second.token.RefreshToken, http.StatusBadRequest); raced.Error != "invalid_grant" ||
		!strings.Contains(raced.Description, "less than a minute ago") || raced.URI != "" || strings.Contains(raced.Description, "Signed out") {
		t.Fatalf("refresh token rotated just now = %+v", raced)
	}
	if status, _, body := e.bearer(next.AccessToken); status != http.StatusOK {
		t.Fatalf("connector after a refresh token rotated just now was used again = %d %s, want kept", status, body)
	}
	e.skew.Store(int64(store.RefreshReuseGrace))
	if reused := e.refresh(t, second, second.token.RefreshToken, http.StatusBadRequest); !strings.Contains(reused.Description, "already used") || reused.URI != signInGuide {
		t.Fatalf("reused refresh token = %+v", reused)
	}
	if status, _, body := e.bearer(next.AccessToken); status != http.StatusUnauthorized {
		t.Fatalf("connector after a reused refresh token = %d %s, want revoked", status, body)
	}
	if lost := e.refresh(t, second, next.RefreshToken, http.StatusBadRequest); lost.URI != signInGuide || !strings.Contains(lost.Description, signInAgain) {
		t.Error("missing sign-in instructions after revocation")
	}
	var lost protocol.ConnectorListResult
	if err := e.admin.Call(protocol.MethodConnectorList, struct{}{}, &lost); err != nil || len(lost.Connectors) != 0 ||
		len(lost.SignedOut) != 1 || lost.SignedOut[0].Reason != "reused" {
		t.Fatalf("connector list after automatic revocation = %+v, %v", lost, err)
	}
	var audit protocol.AuditListResult
	if err := e.admin.Call(protocol.MethodAuditList, protocol.AuditListParams{Limit: 1}, &audit); err != nil {
		t.Fatal(err)
	}
	if len(audit.Entries) != 1 || audit.Entries[0].Method != "connector.reused" || audit.Entries[0].Client != "Test client" ||
		audit.Entries[0].ConnectorID == "" || audit.Entries[0].Target != audit.Entries[0].ConnectorID {
		t.Fatalf("newest audit entry = %+v, want the reused connector's revocation", audit.Entries)
	}

	third := e.connect(t, allScopes...)
	if err := e.db.RevokeDevice(ctx, e.deviceID, ""); err != nil {
		t.Fatal(err)
	}
	if status, _, body := e.bearer(third.token.AccessToken); status != http.StatusUnauthorized || !strings.Contains(body, "revoked") {
		t.Fatalf("connector of a revoked device = %d %s", status, body)
	}
	if refused := e.refresh(t, third, third.token.RefreshToken, http.StatusBadRequest); !strings.Contains(refused.Description, "revoked") || refused.URI != signInGuide {
		t.Fatalf("refresh on a revoked device = %+v", refused)
	}
}

func TestConnectorRejectsEarlierControlConsent(t *testing.T) {
	h := &handler{ssh: new(sshd.Server), now: time.Now, unnoticed: map[string]time.Time{}, wrong: map[netip.Prefix]wrongCodes{}}
	res := resource{base: "https://connector.example/mcp"}
	payload, err := json.Marshal(authRequest{Resource: res.base})
	if err != nil {
		t.Fatal(err)
	}
	for _, purpose := range []string{"consent", "consent-v2"} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/authorize", nil)
		req.PostForm = url.Values{"request": {h.sign(purpose, payload)}, "scope": {"control"}}
		out := httptest.NewRecorder()
		h.authorizeAllow(out, req, res)
		if out.Code != http.StatusBadRequest {
			t.Errorf("old consent form %q reached code verification, status %d", purpose, out.Code)
		}
	}
}

// The consent page grants read always and write and control only when
// checked, tools/list shows only the granted tools, and a connector's
// write calls are limited per minute with the time to retry.
func TestConnectorScopes(t *testing.T) {
	e := newEnv(t)
	tools := func(c *connection) []string {
		var names []string
		for tool, err := range c.session.Tools(t.Context(), nil) {
			if err != nil {
				t.Fatal(err)
			}
			names = append(names, tool.Name)
		}
		slices.Sort(names)
		return names
	}
	reader := e.connect(t)
	if got, want := tools(reader), sorted(readTools); !slices.Equal(got, want) {
		t.Fatalf("tools with no box checked = %v, want %v", got, want)
	}
	for name, args := range map[string]map[string]any{
		"cloudfield_launch_session":  {"workspace_id": e.ws.ID, "harness": "claude", "task": "t"},
		"cloudfield_message_session": {"run_id": "run-1", "message": "m"},
		"cloudfield_stop_session":    {"run_id": "run-1", "acknowledge": true},
		"cloudfield_allow_for_now":   {"state": "on", "hours": 8, "confirm": true},
		"cloudfield_answer":          {"run_id": "run-1", "answer_id": "q-1", "answer": "a"},
	} {
		res, err := reader.session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err == nil && !res.IsError {
			t.Fatalf("%s by name without its scope = %+v", name, res)
		}
	}
	if got := e.runs.launches(); len(got) != 0 {
		t.Fatalf("launches without the write scope = %v", got)
	}
	writer := e.connect(t, "write", "admin", protocol.ConnectorControlV2, protocol.ConnectorControlV3)
	if got, want := tools(writer), sorted(readTools, writeTools); !slices.Equal(got, want) {
		t.Fatalf("tools with write checked = %v, want %v", got, want)
	}
	var list protocol.ConnectorListResult
	if err := e.admin.Call(protocol.MethodConnectorList, struct{}{}, &list); err != nil {
		t.Fatal(err)
	}
	scopes := make([]string, 0, len(list.Connectors))
	for _, c := range list.Connectors {
		scopes = append(scopes, strings.Join(c.Scopes, " "))
	}
	if slices.Sort(scopes); !slices.Equal(scopes, []string{"read", "read write"}) {
		t.Fatalf("connector.list = %+v", list)
	}

	launch := map[string]any{"workspace_id": e.ws.ID, "harness": "claude", "task": "t"}
	for range writeBurst {
		e.callTool(t, writer.session, "cloudfield_launch_session", launch)
	}
	res, err := writer.session.CallTool(t.Context(), &mcp.CallToolParams{Name: "cloudfield_launch_session", Arguments: launch})
	if err != nil {
		t.Fatal(err)
	}
	if text := fmt.Sprint(res.Content[0].(*mcp.TextContent).Text); !res.IsError ||
		!strings.Contains(text, fmt.Sprintf("used its %d write calls and gets one more every 2s; retry in 2s", writeBurst)) {
		t.Fatalf("write call over the limit = %v %s", res.IsError, text)
	}
	e.callTool(t, writer.session, "cloudfield_list_sessions", nil)
	e.skew.Store(int64(2 * time.Second))
	e.callTool(t, writer.session, "cloudfield_launch_session", launch)
}

func TestConnectorCannotSelectAnotherMembersLogin(t *testing.T) {
	e := newEnv(t)
	writer := e.connect(t, "write")
	res, err := writer.session.CallTool(t.Context(), &mcp.CallToolParams{Name: "cloudfield_launch_session", Arguments: map[string]any{
		"workspace_id": e.ws.ID, "harness": "claude", "task": "test", "account_member_id": "mem-other",
	}})
	if err == nil && !res.IsError {
		t.Fatalf("accepted foreign account: %v", res.Content)
	}
	if got := e.runs.launches(); len(got) != 0 {
		t.Fatalf("unexpected launches: %v", got)
	}
}

// connector.revoke ends a connector at once: its open session, its
// access token and its refresh token all fail on their next use, and
// audit history keeps its creation, its write calls and its revocation.
func TestRevokeEndsEveryTokenAndOpenSession(t *testing.T) {
	e := newEnv(t)
	c := e.connect(t, allScopes...)
	e.callTool(t, c.session, "cloudfield_launch_session", map[string]any{"workspace_id": e.ws.ID, "harness": "claude", "task": "t"})
	var list protocol.ConnectorListResult
	if err := e.admin.Call(protocol.MethodConnectorList, struct{}{}, &list); err != nil || len(list.Connectors) != 1 {
		t.Fatalf("connector.list = %+v %v", list, err)
	}
	id := list.Connectors[0].ID
	if err := e.admin.Call(protocol.MethodConnectorRevoke, protocol.ConnectorRevokeParams{ConnectorID: id}, nil); err != nil {
		t.Fatal(err)
	}

	if res, err := c.session.CallTool(t.Context(), &mcp.CallToolParams{Name: "cloudfield_list_sessions"}); err == nil && !res.IsError {
		t.Fatalf("the open session's call after revoke = %+v, want refused", res)
	}
	if status, _, body := e.bearer(c.token.AccessToken); status != http.StatusUnauthorized || !strings.Contains(body, "revoked") {
		t.Fatalf("access token after revoke = %d %s, want 401", status, body)
	}
	if refused := e.refresh(t, c, c.token.RefreshToken, http.StatusBadRequest); refused.Error != "invalid_grant" || !strings.Contains(refused.Description, "revoked") {
		t.Fatalf("refresh token after revoke = %+v", refused)
	}
	if got := e.runs.launches(); len(got) != 1 {
		t.Fatalf("launches = %v, want only the one before revoke", got)
	}

	var audit protocol.AuditListResult
	if err := e.admin.Call(protocol.MethodAuditList, protocol.AuditListParams{}, &audit); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range audit.Entries {
		got = append(got, a.Via+" "+a.Method+" "+a.ConnectorID+" "+a.Target+" "+a.Outcome)
	}
	run := ""
	if len(audit.Entries) == 3 {
		run = audit.Entries[1].Target
	}
	want := []string{
		"cli connector.revoke  " + id + " ok",
		"connector run.launch " + id + " " + run + " ok",
		"connector connector.create " + id + " " + id + " ok",
	}
	if !slices.Equal(got, want) || !strings.HasPrefix(run, "run-") {
		t.Fatalf("audit.list = %q, want %q", got, want)
	}
	var filtered protocol.AuditListResult
	if err := e.admin.Call(protocol.MethodAuditList, protocol.AuditListParams{ConnectorID: id}, &filtered); err != nil || len(filtered.Entries) != 3 {
		t.Fatalf("audit.list for %s = %+v %v, want its calls and its revocation", id, filtered.Entries, err)
	}
}

func TestConnectorRollingRefreshWindow(t *testing.T) {
	e := newEnv(t)
	c := e.connect(t)
	const window = 30 * 24 * time.Hour
	e.skew.Store(int64(window - time.Second))
	first := e.refresh(t, c, c.token.RefreshToken, http.StatusOK)
	e.skew.Store(int64(window + time.Hour))
	second := e.refresh(t, c, first.RefreshToken, http.StatusOK)
	if status, _, _ := e.bearer(second.AccessToken); status != http.StatusOK {
		t.Fatalf("access after renewal returned %d", status)
	}
	e.skew.Store(int64(2*window + time.Hour))
	if expired := e.refresh(t, c, second.RefreshToken, http.StatusBadRequest); expired.Error != "invalid_grant" ||
		expired.URI != signInGuide || !strings.Contains(expired.Description, "lapsed after 30 days unused") ||
		!strings.Contains(expired.Description, "Signed out. Sign in again here ("+signInGuide+")") {
		t.Fatalf("refresh at inactivity deadline returned %q", expired.Error)
	}
	if _, err := e.db.PendingConnectorNotices(t.Context(), time.Now().Add(2*window+time.Hour)); err != nil {
		t.Fatal(err)
	}
	if swept := e.refresh(t, c, second.RefreshToken, http.StatusBadRequest); swept.Error != "invalid_grant" ||
		swept.URI != signInGuide || !strings.Contains(swept.Description, "lapsed, or the connector was revoked") ||
		!strings.Contains(swept.Description, "Signed out. Sign in again here ("+signInGuide+")") {
		t.Fatalf("refresh after cleanup returned %q", swept.Error)
	}
}

// Refreshes racing with one refresh token must rotate it once and keep
// the connector.
func TestConnectorExpiryAndConcurrentRefresh(t *testing.T) {
	e := newEnv(t)
	c := e.connect(t)
	e.skew.Store(int64(accessTokenTTL))
	status, header, body := e.bearer(c.token.AccessToken)
	if challenge := header.Get("WWW-Authenticate"); status != http.StatusUnauthorized || !strings.Contains(challenge, "resource_metadata=") ||
		!strings.Contains(body, "the access token expired at") || strings.Contains(body, "Signed out") {
		t.Fatalf("expired access token = %d %q %s, want 401 naming the metadata", status, challenge, body)
	}
	refreshed := e.refresh(t, c, c.token.RefreshToken, http.StatusOK)
	if status, _, body := e.bearer(refreshed.AccessToken); status != http.StatusOK {
		t.Fatalf("the refreshed access token = %d %s", status, body)
	}

	const racers = 8
	type reply struct {
		status int
		body   string
	}
	replies := make(chan reply, racers)
	var wg sync.WaitGroup
	for range racers {
		wg.Go(func() {
			resp, err := http.PostForm(e.base+"/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {c.clientID},
				"refresh_token": {refreshed.RefreshToken}, "resource": {e.base}})
			if err != nil {
				replies <- reply{body: err.Error()}
				return
			}
			body, _ := readBody(resp)
			replies <- reply{resp.StatusCode, body}
		})
	}
	wg.Wait()
	close(replies)
	var winners []tokenReply
	for r := range replies {
		switch r.status {
		case http.StatusOK:
			var won tokenReply
			if err := json.Unmarshal([]byte(r.body), &won); err != nil {
				t.Fatalf("the winning refresh = %s: %v", r.body, err)
			}
			winners = append(winners, won)
		case http.StatusBadRequest:
		default:
			t.Fatalf("a racing refresh = %d %s", r.status, r.body)
		}
	}
	if len(winners) != 1 {
		t.Fatalf("%d of %d racing refreshes got tokens, want 1", len(winners), racers)
	}
	if status, _, body := e.bearer(winners[0].AccessToken); status != http.StatusOK {
		t.Fatalf("the winning access token = %d %s", status, body)
	}
	if next := e.refresh(t, c, winners[0].RefreshToken, http.StatusOK); next.AccessToken == "" {
		t.Fatal("the winning refresh token issued no access token")
	}
	var list protocol.ConnectorListResult
	if err := e.admin.Call(protocol.MethodConnectorList, struct{}{}, &list); err != nil || len(list.Connectors) != 1 {
		t.Fatalf("connector.list after racing refreshes = %+v %v, want the connector kept", list, err)
	}
}

// Wrong pairing codes lock out only the address that sent them, so no one
// can deny pairing to another member.
func TestWrongCodesLockOutOnlyTheirAddress(t *testing.T) {
	e := newEnv(t)
	post := e.consentPoster(t)
	for range wrongCodeLimit {
		if status, _ := post("[2001:db8::1]:4000", "zzzz-zzzz"); status != http.StatusForbidden {
			t.Fatalf("wrong code = %d", status)
		}
	}
	if status, body := post("[2001:db8::2]:4001", "zzzz-zzzz"); status != http.StatusTooManyRequests || !strings.Contains(body, "came from your address") {
		t.Fatalf("wrong code from the same /64 after the limit = %d %s", status, body)
	}
	if status, body := post("192.0.2.7:5000", e.mintCode(t)); status != http.StatusSeeOther {
		t.Fatalf("right code from another address = %d %s", status, body)
	}
}

// An address whose window of wrong codes has passed starts a new one,
// rather than guessing freely until the next sweep forgets it: here the
// sweep at 65s keeps the address's window from 10s.
func TestWrongCodeWindowRestarts(t *testing.T) {
	e := newEnv(t)
	post := e.consentPoster(t)
	post("192.0.2.1:4000", "zzzz-zzzz")
	e.skew.Store(int64(10 * time.Second))
	post("192.0.2.2:4000", "zzzz-zzzz")
	e.skew.Store(int64(65 * time.Second))
	post("192.0.2.3:4000", "zzzz-zzzz")
	e.skew.Store(int64(75 * time.Second))
	checked := 0
	for range 1000 {
		switch status, body := post("192.0.2.2:4000", "zzzz-zzzz"); status {
		case http.StatusForbidden:
			checked++
		case http.StatusTooManyRequests:
		default:
			t.Fatalf("wrong code = %d %s", status, body)
		}
	}
	if checked != wrongCodeLimit {
		t.Fatalf("checked %d of 1000 wrong codes from one address in a minute, want %d", checked, wrongCodeLimit)
	}
}

// Wrong codes from many addresses, each under its own limit, stop pairing
// server-wide at serverWrongCodeLimit a minute, and it resumes after.
func TestWrongCodesServerWideCeiling(t *testing.T) {
	e := newEnv(t)
	post := e.consentPoster(t)
	for i := range serverWrongCodeLimit {
		from := fmt.Sprintf("[2001:db8:0:%x::1]:4000", i/wrongCodeLimit)
		if status, body := post(from, "zzzz-zzzz"); status != http.StatusForbidden {
			t.Fatalf("wrong code %d from %s = %d %s", i, from, status, body)
		}
	}
	code := e.mintCode(t)
	if status, body := post("192.0.2.7:5000", code); status != http.StatusTooManyRequests ||
		!strings.Contains(body, fmt.Sprintf("%d wrong codes came to this server from all addresses", serverWrongCodeLimit)) {
		t.Fatalf("right code past the server-wide limit = %d %s", status, body)
	}
	e.skew.Store(int64(wrongCodeWindow))
	if status, body := post("192.0.2.7:5000", code); status != http.StatusSeeOther {
		t.Fatalf("right code a minute later = %d %s", status, body)
	}
}

// The write buckets of connectors idle for a minute are dropped.
func TestWriteBucketsOfIdleConnectorsDropped(t *testing.T) {
	h := &handler{writes: map[string]*rate.Limiter{}}
	now := time.Now()
	for range writeBurst {
		if err := h.allowWrite("con-a", now); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.allowWrite("con-b", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, kept := h.writes["con-a"]; kept || len(h.writes) != 1 {
		t.Fatalf("write buckets a minute later = %v", slices.Collect(maps.Keys(h.writes)))
	}
}

// A sign-in issued within ClockSkew of the handler's start, by the edge's
// clock, may have been issued before it by this one, so it is refused.
func TestAssertionsBeforeStartRefused(t *testing.T) {
	started := time.Now()
	h := &handler{started: started}
	for _, tt := range []struct {
		issued time.Time
		ok     bool
	}{
		{started.Add(-time.Second), false},
		{started, false},
		{started.Add(edgeproto.ClockSkew - time.Nanosecond), false},
		{started.Add(edgeproto.ClockSkew), true},
	} {
		if err := h.beforeStart(tt.issued); (err == nil) != tt.ok {
			t.Fatalf("beforeStart(started+%s) = %v, want ok %v", tt.issued.Sub(started), err, tt.ok)
		}
	}
}

// An edge before VersionConnectorSignIn passes a client's own
// Cloudfield-Edge-Browser through, so the handler binds no sign-in to it.
func TestBrowserOnlyFromBindingEdge(t *testing.T) {
	srv := new(sshd.Server)
	edge := &edgeAt{}
	srv.SetEdgeOwner(edge)
	h := &handler{ssh: srv}
	r := httptest.NewRequest(http.MethodPost, "/mcp/authorize", nil)
	r.Header.Set(edgeproto.HeaderBrowser, "forged")
	edge.version.Store(edgeproto.VersionConnectorSignIn - 1)
	if got := h.edgeBrowser(r); got != "" {
		t.Fatalf("browser from a protocol %d edge = %q, want none", edge.version.Load(), got)
	}
	edge.version.Store(edgeproto.VersionConnectorSignIn)
	if got := h.edgeBrowser(r); got != "forged" {
		t.Fatalf("browser from a protocol %d edge = %q, want its header", edge.version.Load(), got)
	}
}

// consentPoster posts a consent form for one authorization request with a
// pairing code, as the edge relays it from a client address.
func (e *env) consentPoster(t *testing.T) func(from, code string) (int, string) {
	t.Helper()
	resp, err := http.Get(e.base + "/authorize?" + url.Values{"response_type": {"code"}, "client_id": {e.clientID},
		"redirect_uri": {e.redirect}, "code_challenge": {oauth2.S256ChallengeFromVerifier(oauth2.GenerateVerifier())},
		"code_challenge_method": {"S256"}, "resource": {e.base}}.Encode())
	if err != nil {
		t.Fatal(err)
	}
	page, _ := readBody(resp)
	m := requestField.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("consent page = %d %s", resp.StatusCode, page)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(from, code string) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, e.base+"/authorize", strings.NewReader(url.Values{"request": {m[1]}, "code": {code}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set(edgeproto.HeaderClientAddr, from)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := readBody(resp)
		return resp.StatusCode, body
	}
}

type env struct {
	db       *store.DB
	runs     *fakeRuns
	ws       *domain.Workspace
	edge     *edgeAt
	origin   string
	base     string
	deviceID domain.DeviceID
	// clientID is the client_id metadata document the test serves, on
	// clientHost, which lists redirect.
	clientID, clientHost, redirect string
	// device calls as the member over their GitHub-signed-in device key,
	// admin over the tailnet, with no device.
	device, admin *protocol.Client
	// skew moves the handler's clock, frozen at the env's start, forward.
	skew *atomic.Int64
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	db, err := storetest.Open(filepath.Join(dir, "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	bus, err := events.NewInProc(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })

	deviceKey := newSigner(t)
	member := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Color: "#e6194b", Role: domain.RoleAdmin}
	if err = storetest.GitHubMember(ctx, db, member, deviceKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	dev, err := db.GetDeviceByCredential(ctx, edgeproto.DeviceKeyLine(deviceKey.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{Name: "proj", BaseBranch: "main", OwnerID: member.ID}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}

	runs := &fakeRuns{}
	whois := tailnet{login: member.TailnetLogin}
	srv, err := sshd.New(sshd.Config{Addr: "127.0.0.1:0", HostKeyPath: filepath.Join(dir, "ssh", "host_ed25519_key"),
		Store: db, Bus: bus, Git: noGit{}, PTY: noPTY{}, Runs: runs, Name: "devbox", WhoIs: whois})
	if err != nil {
		t.Fatal(err)
	}
	serveCtx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- srv.Serve(serveCtx) }()
	t.Cleanup(func() {
		cancel()
		_ = srv.Close()
		<-served
	})
	for srv.Addr() == nil {
		time.Sleep(time.Millisecond)
	}

	clientLn := listen(t)
	clientHost := clientLn.Addr().String()
	clientID, redirect := "https://"+clientHost+"/client.json", "https://"+clientHost+"/callback"
	doc, err := json.Marshal(map[string]any{"client_id": clientID, "client_name": "Test client", "redirect_uris": []string{redirect}})
	if err != nil {
		t.Fatal(err)
	}
	clients := http.NewServeMux()
	clients.HandleFunc("GET /client.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(doc)
	})
	clientSrv := serve(t, clientLn, clients, true)

	ln := listen(t)
	origin := "http://" + ln.Addr().String()
	edge := &edgeAt{origin: origin}
	edge.version.Store(2)
	srv.SetEdgeOwner(edge)
	h, err := New(Config{BaseURL: srv.ConnectorURL(), Store: db, SSH: srv, KeyPath: filepath.Join(dir, "connector", "hmac.key"),
		ClientHosts: []string{clientHost}, Transport: clientSrv.Client().Transport})
	if err != nil {
		t.Fatal(err)
	}
	skew := new(atomic.Int64)
	start := time.Now()
	h.(*handler).now = func() time.Time { return start.Add(time.Duration(skew.Load())) }
	serve(t, ln, h, false)

	return &env{db: db, runs: runs, ws: ws, edge: edge, origin: origin, base: srv.ConnectorURL(), deviceID: dev.ID,
		clientID: clientID, clientHost: clientHost, redirect: redirect,
		device: dialControl(t, srv.Addr().String(), protocol.DeviceUser, ssh.PublicKeys(deviceKey)),
		admin:  dialControl(t, srv.Addr().String(), "cloudfield"), skew: skew}
}

// tailnet is the server's WhoIs: every connection comes from login.
type tailnet struct{ login string }

func (w tailnet) WhoIs(context.Context, string) (sshd.WhoIsIdentity, error) {
	return sshd.WhoIsIdentity{Login: w.login, NodeID: "node-" + w.login}, nil
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln
}

// serve serves h on ln, whose address the caller needed before h existed.
func serve(t *testing.T, ln net.Listener, h http.Handler, tls bool) *httptest.Server {
	t.Helper()
	ts := httptest.NewUnstartedServer(h)
	_ = ts.Listener.Close()
	ts.Listener = ln
	if tls {
		ts.StartTLS()
	} else {
		ts.Start()
	}
	t.Cleanup(ts.Close)
	return ts
}

// connection is one connector a client authorized.
type connection struct {
	session  *mcp.ClientSession
	token    *oauth2.Token
	clientID string
}

// The connector's tools by scope.
var (
	readTools = []string{"cloudfield_list_workspaces", "cloudfield_list_sessions", "cloudfield_get_session", "cloudfield_session_history",
		"cloudfield_needs_attention", "cloudfield_read_request", "cloudfield_activity_summary", "cloudfield_session_changes",
		"cloudfield_pr_status", "cloudfield_overlaps", "cloudfield_memory_search", "search", "fetch", "cloudfield_launch_options", "cloudfield_changes", "cloudfield_watches"}
	writeTools = []string{"cloudfield_launch_session", "cloudfield_message_session", "cloudfield_answer", "cloudfield_pause_session",
		"cloudfield_resume_session", "cloudfield_mark_reviewed", "cloudfield_session_lifecycle", "cloudfield_memory_add", "cloudfield_memory_pin",
		"cloudfield_watch", "cloudfield_unwatch", "cloudfield_ask_assistant", "cloudfield_decide_assistant_card"}
	controlTools = []string{"cloudfield_allow_for_now", "cloudfield_decide_approval", "cloudfield_stop_session", "cloudfield_handoff_session",
		"cloudfield_pr_create", "cloudfield_pr_merge", "cloudfield_publish_session", "cloudfield_switch_session_mode"}
)

func sorted(lists ...[]string) []string {
	out := slices.Concat(lists...)
	slices.Sort(out)
	return out
}

// allScopes checks both boxes on the consent page.
var allScopes = []string{"write", "control"}

// connect mints a pairing code on the member's device and lets go-sdk's
// client discover and authorize with the test's client_id metadata
// document, pasting a wrong code first and checking the boxes of scopes.
func (e *env) connect(t *testing.T, scopes ...string) *connection {
	t.Helper()
	code := e.mintCode(t)
	c := &connection{clientID: e.clientID}
	handler, err := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		ClientIDMetadataDocumentConfig: &auth.ClientIDMetadataDocumentConfig{URL: e.clientID},
		RedirectURL:                    e.redirect,
		AuthorizationCodeFetcher: func(_ context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			return e.consent(args.URL, code, scopes)
		},
		RequestRefreshToken: true,
		NewTokenSource: func(_ context.Context, _ *oauth2.Config, token *oauth2.Token) (oauth2.TokenSource, error) {
			c.token = token
			return oauth2.StaticTokenSource(token), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil)
	c.session, err = client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: e.base, OAuthHandler: handler, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.session.Close() })
	return c
}

// mintCode mints a pairing code on the member's device, as cloudfield mcp does.
func (e *env) mintCode(t *testing.T) string {
	t.Helper()
	var code protocol.ConnectorCodeResult
	if err := e.device.Call(protocol.MethodConnectorCode, struct{}{}, &code); err != nil {
		t.Fatal(err)
	}
	if code.URL != e.base {
		t.Fatalf("connector.code url = %s, want %s", code.URL, e.base)
	}
	return code.Code
}

var requestField = regexp.MustCompile(`name="request" value="([^"]+)"`)

// consent is the member in the browser: it opens the consent page, pastes
// a wrong code, then the right one with the boxes of scopes checked, and
// returns where it was sent.
func (e *env) consent(authURL, code string, scopes []string) (*auth.AuthorizationResult, error) {
	browser := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := browser.Get(authURL)
	if err != nil {
		return nil, err
	}
	page, err := readBody(resp)
	if err != nil {
		return nil, err
	}
	m := requestField.FindStringSubmatch(page)
	if resp.StatusCode != http.StatusOK || m == nil || !strings.Contains(page, "Connect <strong>Test client ("+e.clientHost+")</strong> to <strong>devbox</strong>") ||
		!strings.Contains(page, `value="write">`) || !strings.Contains(page, `value="control">`) ||
		strings.Contains(page, "autofocus") || !strings.Contains(page, "edge decrypts") ||
		!strings.Contains(page, `<strong class="warn">This includes pushing session branches, creating and merging pull requests, and turning on automatic tool approvals for <span class="limit">up to 8 hours</span> in your open and new sessions.</strong>`) {
		return nil, fmt.Errorf("unexpected consent page or scope description (status %d)", resp.StatusCode)
	}
	if resp, err = browser.PostForm(authURL, url.Values{"request": {m[1]}, "code": {"zzzz-zzzz"}}); err != nil {
		return nil, err
	}
	if page, err = readBody(resp); err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(page, "wrong, expired or already used") {
		return nil, fmt.Errorf("wrong code = %d %s", resp.StatusCode, page)
	}
	if resp, err = browser.PostForm(authURL, url.Values{"request": {m[1]}, "code": {code}, "scope": scopes}); err != nil {
		return nil, err
	}
	if _, err = readBody(resp); err != nil {
		return nil, err
	}
	loc, err := resp.Location()
	if err != nil || resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(loc.String(), e.redirect+"?") {
		return nil, fmt.Errorf("right code = %d %v %v", resp.StatusCode, loc, err)
	}
	q := loc.Query()
	return &auth.AuthorizationResult{Code: q.Get("code"), State: q.Get("state"), Iss: q.Get("iss")}, nil
}

func readBody(resp *http.Response) (string, error) {
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

type tokenReply struct {
	tokenResponse
	tokenError
}

func (e *env) refresh(t *testing.T, c *connection, refreshToken string, want int) tokenReply {
	t.Helper()
	return e.tokenRequest(t, url.Values{"grant_type": {"refresh_token"}, "client_id": {c.clientID},
		"refresh_token": {refreshToken}, "resource": {e.base}}, want)
}

func (e *env) tokenRequest(t *testing.T, form url.Values, want int) tokenReply {
	t.Helper()
	resp, err := http.PostForm(e.base+"/token", form)
	if err != nil {
		t.Fatal(err)
	}
	body, err := readBody(resp)
	if err != nil {
		t.Fatal(err)
	}
	var out tokenReply
	if err := json.Unmarshal([]byte(body), &out); err != nil || resp.StatusCode != want {
		t.Fatalf("token %s = %d %s, want %d", form.Get("grant_type"), resp.StatusCode, body, want)
	}
	return out
}

// bearer posts tools/list with token and returns the answer.
func (e *env) bearer(token string) (int, http.Header, string) {
	req, _ := http.NewRequest(http.MethodPost, e.base, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err.Error()
	}
	body, _ := readBody(resp)
	return resp.StatusCode, resp.Header, body
}

// session connects with token alone, as a client holding it would.
func (e *env) session(t *testing.T, token string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil)
	httpClient := &http.Client{Transport: &oauth2.Transport{Source: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token})}}
	cs, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: e.base, HTTPClient: httpClient, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func (e *env) callTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(res.StructuredContent)
	if res.IsError {
		t.Fatalf("%s failed: %+v", name, res.Content)
	}
	return string(out)
}

func getJSON(t *testing.T, u string, out any) {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d %v", u, resp.StatusCode, err)
	}
}

func newSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

// dialControl opens the control channel as the CLI does: a device as
// protocol.DeviceUser with its key, a tailnet member as any other user
// with no key.
func dialControl(t *testing.T, addr, user string, auth ...ssh.AuthMethod) *protocol.Client {
	t.Helper()
	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{User: user, Auth: auth,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	sess, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.RequestSubsystem(protocol.SubsystemControl); err != nil {
		t.Fatal(err)
	}
	return protocol.NewClient(struct {
		io.Reader
		io.WriteCloser
	}{stdout, stdin})
}

type (
	noGit struct{ sshd.GitTransport }
	noPTY struct{ sshd.PTYAttacher }
)

// edgeAt is an edge at origin speaking version, as far as connectors go.
// relays, when set, are its relay origins instead of origin alone, and
// notices are the verified notices it sent.
type edgeAt struct {
	sshd.EdgeOwner
	origin  string
	version atomic.Int64
	mu      sync.Mutex
	relays  []string
	notices edgeagent.StoredNotices
	err     error
	// unclaimed is an edge that reports the server not claimed.
	unclaimed atomic.Bool
	// dropAfter, when set, is how many more EdgeVersion reads see the
	// edge before it drops to version 0.
	dropAfter atomic.Int64
	// reads counts Notices calls.
	reads atomic.Int64
}

func (e *edgeAt) ConnectorOrigins() []string {
	if e.version.Load() < int64(edgeproto.VersionRelayOrigin) || e.unclaimed.Load() {
		return nil
	}
	return e.RelayOrigins()
}

func (e *edgeAt) Origin() string { return e.origin }

func (e *edgeAt) EdgeVersion() int {
	if e.dropAfter.Load() > 0 && e.dropAfter.Add(-1) == 0 {
		defer e.version.Store(0)
	}
	return int(e.version.Load())
}

func (e *edgeAt) RelayOrigins() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.relays != nil {
		return slices.Clone(e.relays)
	}
	return []string{e.origin}
}

func (e *edgeAt) Notices() (edgeagent.StoredNotices, error) {
	e.reads.Add(1)
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.notices, e.err
}

func (e *edgeAt) setErr(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.err = err
}

func (e *edgeAt) set(relays []string, notices edgeagent.StoredNotices) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.relays, e.notices = relays, notices
}

// fakeRuns records launches, with the connector client each came via, and
// closes, and answers the reads a run snapshot makes.
type fakeRuns struct {
	sshd.RunController
	mu       sync.Mutex
	launched []string
	closed   []string
	closeErr error
}

func (f *fakeRuns) Launch(ctx context.Context, ws domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode) (*domain.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	launch := fmt.Sprintf("%s %s %s via %s", ws, harness, task, domain.ViaFrom(ctx))
	if account != member {
		launch += " on " + string(account)
	}
	f.launched = append(f.launched, launch)
	return &domain.Run{ID: "run-launched", WorkspaceID: ws, MemberID: member, AccountMemberID: account, Task: task, Harness: harness, Mode: mode,
		Status: domain.RunQueued}, nil
}

func (f *fakeRuns) LaunchWithOptions(ctx context.Context, ws domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode,
	opts domain.LaunchOptions) (*domain.Run, error) {
	r, err := f.Launch(ctx, ws, member, account, task, harness, mode)
	if err == nil {
		r.Fallback = opts.Fallback
	}
	return r, err
}

func (*fakeRuns) LoginUsageUnknown(context.Context, domain.MemberID, domain.Account, string) (bool, error) {
	return false, nil
}

func (*fakeRuns) WakeRefusal(string, domain.LaunchMode) error { return nil }

func (*fakeRuns) AgentOverridden(string) bool { return false }

func (*fakeRuns) AgentSwitchable(context.Context, domain.MemberID, domain.MemberID, string) (bool, error) {
	return false, nil
}

func (f *fakeRuns) launches() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.launched)
}

func (*fakeRuns) Sandbox(domain.RunID) scheduler.SandboxState {
	return scheduler.SandboxState{State: protocol.SandboxAwake}
}

func (*fakeRuns) Paused(domain.RunID) bool                                     { return false }
func (*fakeRuns) Sleep(domain.RunID) scheduler.SleepState                      { return scheduler.SleepState{} }
func (*fakeRuns) WakeRun(context.Context, domain.RunID, domain.MemberID) error { return nil }
func (*fakeRuns) SettleSleep(context.Context, domain.RunID) error              { return nil }
func (*fakeRuns) DefaultMode(context.Context, domain.MemberID, domain.MemberID, string) (domain.LaunchMode, error) {
	return domain.LaunchACP, nil
}
func (*fakeRuns) OpenConversation(context.Context, domain.RunID, domain.MemberID, bool) (bool, error) {
	return false, nil
}
func (*fakeRuns) PendingInputs(domain.RunID) []domain.RunInputRequest      { return nil }
func (*fakeRuns) InputState(domain.RunID) ([]domain.RunInputRequest, bool) { return nil, false }
func (*fakeRuns) LoginProblem(domain.MemberID, domain.MemberID, string, harness.Profile) (string, bool, error) {
	return "", false, nil
}
func (*fakeRuns) Cause(domain.RunID, domain.RunActivity) events.RunStatusCause  { return "" }
func (*fakeRuns) Stalled(domain.RunID, domain.RunActivity) domain.Stall         { return "" }
func (*fakeRuns) Warning(domain.RunID, domain.RunActivity) string               { return "" }
func (*fakeRuns) InputOpened(domain.RunID) map[domain.RunInputRequest]time.Time { return nil }
func (*fakeRuns) Wait(domain.RunID, domain.RunActivity) *domain.RunWait         { return nil }
func (*fakeRuns) Liveness(domain.RunID) (domain.RunLiveness, bool) {
	return domain.RunLiveness{}, false
}
func (*fakeRuns) Switching(domain.RunID) domain.LaunchMode   { return "" }
func (*fakeRuns) CurrentTurn(domain.RunID) (time.Time, bool) { return time.Time{}, false }
func (*fakeRuns) Owned() ([]domain.RunID, error)             { return nil, nil }
func (*fakeRuns) PublishRefusals(context.Context, *domain.Run) []protocol.PublishRefusal {
	return nil
}

// A client whose client_name is the Assistant's mark, or holds a hidden or
// direction character, is refused before anyone is asked to approve it.
func TestClientNamedTheAssistantIsRefused(t *testing.T) {
	var name atomic.Value
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "https://" + r.Host + "/client.json", "client_name": name.Load(), "redirect_uris": []string{"https://" + r.Host + "/cb"}})
	}))
	defer ts.Close()
	h := &handler{fetch: ts.Client()}
	for _, c := range []struct {
		name    string
		refused bool
	}{{"Test client", false}, {"the \u0410ssistant", false}, {"the Assistant", true}, {"THE ASSISTANT ", true}, {"Chat\u202eGPT", true}} {
		name.Store(c.name)
		_, err := h.fetchClient(t.Context(), ts.URL+"/client.json")
		if refused := err != nil && strings.Contains(err.Error(), "client name"); refused != c.refused || (!c.refused && err != nil) {
			t.Errorf("client_name %q: %v, want refused %v", c.name, err, c.refused)
		}
	}
}
