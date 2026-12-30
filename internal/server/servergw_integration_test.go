//go:build integration

package server

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"golang.org/x/net/http2"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeagent "github.com/cloudfield-ai/cloudfield/internal/edge/agent"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/reachability"
	"github.com/cloudfield-ai/cloudfield/internal/servergw"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/webgate"
)

// TestIntegrationServerGateway drives the server-hosted dashboard gateway
// the way a phone on the tailnet does: identified by WhoIs alone, it reads
// the capabilities, calls a method, launches a run, follows the event
// stream and types into the run's PTY over the WebSocket - all served
// in-process by the same handlers the SSH transport uses. Then a tagged
// node and a failing resolver are refused, and the HTTPS listener is
// started against a stand-in tailscaled that issues the certificate.
func TestIntegrationServerGateway(t *testing.T) {
	requireBinary(t, "git")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	rt, _, verifyNoLeaks := pickRuntime(t)
	whois := &stubWhoIs{}
	whois.set(sshd.WhoIsIdentity{Login: "ada@example.com", NodeID: "node-ada"}, nil)
	dataDir := filepath.Join(t.TempDir(), "data")
	srv, err := New(ctx, Config{
		DataDir: dataDir, Addr: "127.0.0.1:0", Runtime: rt,
		WhoIs: whois,
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	runDone := make(chan error, 1)
	runCtx, stopServer := context.WithCancel(ctx)
	defer stopServer()
	go func() { runDone <- srv.Run(runCtx) }()
	addr := waitSSHAddr(t, srv)

	gw, err := servergw.New(servergw.Config{SSH: srv.ssh})
	if err != nil {
		t.Fatalf("servergw.New: %v", err)
	}
	defer func() { _ = gw.Close() }()
	web := httptest.NewServer(gw)
	defer web.Close()

	// A tailnet login no member holds is let in by nothing, exactly as over
	// SSH: a browser opening the dashboard gets a plain page naming the way
	// in, and every call the refusal. With no members and no edge, the way
	// in is to claim the server.
	dashboardPage := func(login string, want ...string) {
		t.Helper()
		req, requestErr := http.NewRequestWithContext(ctx, http.MethodGet, web.URL+"/", nil)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
		resp, requestErr := http.DefaultClient.Do(req)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		page, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		ok := resp.StatusCode == http.StatusForbidden && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") &&
			strings.Contains(string(page), "the tailnet login "+login+" is not a member of this server")
		for _, w := range want {
			ok = ok && strings.Contains(string(page), w)
		}
		if !ok {
			t.Fatalf("dashboard page for an unknown login = %d %q: %s", resp.StatusCode, resp.Header.Get("Content-Type"), page)
		}
		var notMember webgate.ErrorBody
		if status := getJSON(t, web.URL+"/api/v1/capabilities", &notMember); status != http.StatusForbidden ||
			notMember.Error == nil || notMember.Error.Code != protocol.CodeDenied ||
			!strings.Contains(notMember.Error.Message, "the tailnet login "+login+" is not a member of this server") {
			t.Fatalf("unknown login: status %d body %+v", status, notMember.Error)
		}
	}
	dashboardPage("ada@example.com", "which has no members yet and no edge (edge-url is empty)",
		"edge claim-code`, then here `cloudfield login` and `cloudfield link --claim <code>`")
	if members, storeErr := srv.Store().ListMembers(ctx); storeErr != nil || len(members) != 0 {
		t.Fatalf("members after an unknown login = %d, %v; want none", len(members), storeErr)
	}

	// Ada set up on the tailnet before GitHub sign-in: her tailnet login
	// identifies her browser. Anyone else's is still refused, now with the
	// invite link as the way in.
	addTailnetMember(ctx, t, srv, "Ada", "ada@example.com", domain.RoleSuperAdmin)
	whois.set(sshd.WhoIsIdentity{Login: "eve@example.com", NodeID: "node-eve"}, nil)
	dashboardPage("eve@example.com", "a tailnet login alone admits nobody",
		"run `cloudfield login`, then `cloudfield link '<invite link>'`",
		"This dashboard is for members who joined by Tailscale login, before this server signed people in with GitHub. "+
			"Everyone else signs in with GitHub, then uses the Cloudfield app or runs: cloudfield link ")
	whois.set(sshd.WhoIsIdentity{Login: "ada@example.com", NodeID: "node-ada"}, nil)
	var caps protocol.GatewayCapabilities
	if status := getJSON(t, web.URL+"/api/v1/capabilities", &caps); status != http.StatusOK {
		t.Fatalf("capabilities status = %d", status)
	}
	if caps.Gateway != "server" || strings.Join(caps.Methods, ",") != "*,"+protocol.CapabilityRunRepos+","+protocol.CapabilityFileOps+","+protocol.CapabilityFileSearch || caps.Local != nil {
		t.Fatalf("capabilities = %+v", caps)
	}
	var info protocol.ServerInfoResult
	if status := postJSON(t, web.URL+"/api/v1/server.info", "", &info); status != http.StatusOK {
		t.Fatalf("server.info status = %d", status)
	}
	if info.Member.Role != string(domain.RoleSuperAdmin) || info.Member.Pending || !info.TailnetIdentityAuth {
		t.Fatalf("server.info = %+v, want Ada, the super admin", info)
	}

	// Seed the workspace over the SSH git transport; the "none" auth
	// resolves the push to the same member.
	ws := &domain.Workspace{Name: "phone", Environment: domain.WorkspaceEnvironment{}, BaseBranch: domain.DefaultBaseBranch}
	if storeErr := srv.Store().CreateWorkspace(ctx, ws); storeErr != nil {
		t.Fatalf("seed workspace: %v", storeErr)
	}
	seedDir := t.TempDir()
	repoURL := fmt.Sprintf("ssh://cloudfield@%s/%s.git", addr, ws.ID)
	gitEnv := append(os.Environ(),
		"GIT_SSH_COMMAND=ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o BatchMode=yes")
	runGit(t, seedDir, gitEnv, "init", "-q", "-b", "main")
	runGit(t, seedDir, gitEnv, "config", "user.name", "E2E")
	runGit(t, seedDir, gitEnv, "config", "user.email", "e2e@localhost")
	runGit(t, seedDir, gitEnv, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(seedDir, "README.md"), "# phone seed\n")
	writeFile(t, filepath.Join(seedDir, "agent.sh"), agentScript)
	runGit(t, seedDir, gitEnv, "add", "-A")
	runGit(t, seedDir, gitEnv, "commit", "-q", "-m", "seed")
	runGit(t, seedDir, gitEnv, "push", "-q", repoURL, "main")

	// Follow the workspace's events before launching so nothing is missed.
	events := dialWS(t, ctx, web.URL, "/ws/events")
	defer func() { _ = events.CloseNow() }()
	if writeErr := wsjson.Write(ctx, events, protocol.SubscribeRequest{WorkspaceID: string(ws.ID)}); writeErr != nil {
		t.Fatal(writeErr)
	}
	var subAck protocol.SubscribeResponse
	if readErr := wsjson.Read(ctx, events, &subAck); readErr != nil || !subAck.OK {
		t.Fatalf("subscribe ack = %+v (%v)", subAck, readErr)
	}
	// A cold run launch can outlast the gateway's ping deadline.
	// Keep reading like the dashboard does while the HTTP call is pending.
	wireEvents := make(chan protocol.Event, 128)
	wireErrors := make(chan error, 1)
	go func() {
		for {
			var ev protocol.Event
			if readErr := wsjson.Read(ctx, events, &ev); readErr != nil {
				wireErrors <- readErr
				return
			}
			select {
			case wireEvents <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()

	t.Setenv("CLOUDFIELD_FAKE_AGENT", "sh /workspace/agent.sh")
	var launched protocol.RunResult
	params, _ := json.Marshal(protocol.RunLaunchParams{
		WorkspaceID: string(ws.ID), Task: "phone e2e", Harness: "fake",
		Mode: string(domain.LaunchTUI),
	})
	if status := postJSON(t, web.URL+"/api/v1/run.launch", string(params), &launched); status != http.StatusOK {
		t.Fatalf("run.launch status = %d", status)
	}
	waitWireEvent(t, ctx, wireEvents, wireErrors, "run.status running", func(ev protocol.Event) bool {
		var p struct{ To string }
		return ev.Type == "run.status" && ev.RunID == launched.Run.ID &&
			json.Unmarshal(ev.Payload, &p) == nil && p.To == string(domain.RunRunning)
	})

	// Attach with write and talk to the agent through the socket.
	attach := dialWS(t, ctx, web.URL, "/ws/attach/"+launched.Run.ID)
	defer func() { _ = attach.CloseNow() }()
	if writeErr := wsjson.Write(ctx, attach, protocol.DashAttachRequest{
		Write: true, Cols: 120, Rows: 30, ControlSessionID: "server-gateway-e2e",
	}); writeErr != nil {
		t.Fatal(writeErr)
	}
	var attachAck protocol.AttachResponse
	if readErr := wsjson.Read(ctx, attach, &attachAck); readErr != nil || !attachAck.OK {
		t.Fatalf("attach ack = %+v (%v)", attachAck, readErr)
	}
	var output bytes.Buffer
	waitTerminalOutput(t, ctx, attach, &output, "agent-ready")
	if writeErr := wsjson.Write(ctx, attach, protocol.DashAttachControl{Type: protocol.DashAttachInput, Data: "ping-gw\r"}); writeErr != nil {
		t.Fatal(writeErr)
	}
	waitTerminalOutput(t, ctx, attach, &output, "got:ping-gw")
	// A clean TUI agent exit keeps the supervisor's login shell available;
	// the attach does not close and the run stays open until an explicit
	// close.
	waitTerminalOutput(t, ctx, attach, &output, "[cloudfield] the agent exited with code 0")
	if writeErr := wsjson.Write(ctx, attach, protocol.DashAttachControl{
		Type: protocol.DashAttachInput, Data: "printf 'gateway-login-shell-ready\\n'\r",
	}); writeErr != nil {
		t.Fatal(writeErr)
	}
	waitTerminalOutput(t, ctx, attach, &output, "gateway-login-shell-ready")

	getParams, _ := json.Marshal(protocol.RunIDParams{RunID: launched.Run.ID})
	var active protocol.RunResult
	if status := postJSON(t, web.URL+"/api/v1/run.get", string(getParams), &active); status != http.StatusOK {
		t.Fatalf("run.get after harness exit status = %d", status)
	}
	if domain.RunStatus(active.Run.Status).Terminal() {
		t.Fatalf("run status after the agent's exit = %q, want it open", active.Run.Status)
	}
	closeParams, _ := json.Marshal(protocol.RunCloseParams{
		RunID: launched.Run.ID, Outcome: string(domain.RunMerged),
	})
	var closed protocol.RunResult
	if status := postJSON(t, web.URL+"/api/v1/run.close", string(closeParams), &closed); status != http.StatusOK {
		t.Fatalf("run.close status = %d", status)
	}
	if closed.Run.Status != string(domain.RunMerged) {
		t.Fatalf("closed run status = %q, want merged", closed.Run.Status)
	}
	waitWireEvent(t, ctx, wireEvents, wireErrors, "run.status merged", func(ev protocol.Event) bool {
		var p struct{ To string }
		return ev.Type == "run.status" && ev.RunID == launched.Run.ID &&
			json.Unmarshal(ev.Payload, &p) == nil && p.To == string(domain.RunMerged)
	})

	// Identity is resolved per request: a tagged node and a resolver that
	// cannot answer are refused with the documented errors.
	whois.set(sshd.WhoIsIdentity{NodeID: "node-ci", Tagged: true}, nil)
	var refusal webgate.ErrorBody
	if status := getJSON(t, web.URL+"/api/v1/capabilities", &refusal); status != http.StatusForbidden ||
		refusal.Error == nil || refusal.Error.Code != protocol.CodeDenied ||
		!strings.HasPrefix(refusal.Error.Message, "tagged tailnet node") {
		t.Fatalf("tagged node: status %d body %+v", status, refusal.Error)
	}
	whois.set(sshd.WhoIsIdentity{}, errors.New("tailscaled is down"))
	refusal = webgate.ErrorBody{}
	if status := getJSON(t, web.URL+"/api/v1/capabilities", &refusal); status != http.StatusServiceUnavailable ||
		refusal.Error == nil || refusal.Error.Code != protocol.CodeUnavailable ||
		!strings.HasPrefix(refusal.Error.Message, "tailnet identity unavailable: ") ||
		!strings.Contains(refusal.Error.Message, "tailscaled is down") {
		t.Fatalf("resolver failure: status %d body %+v", status, refusal.Error)
	}
	whois.set(sshd.WhoIsIdentity{Login: "ada@example.com", NodeID: "node-ada"}, nil)

	// HTTPS on the tailnet: the certificate comes from tailscaled's
	// LocalAPI for the node's MagicDNS name, and Start refuses a tailnet
	// without HTTPS certificates.
	certPEM, keyPEM := selfSignedPair(t, "cloudfield.test")
	issuing := fakeTailscaled(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/localapi/v0/cert/cloudfield.test" || r.URL.Query().Get("type") != "pair" {
			http.Error(w, "unexpected "+r.URL.String(), http.StatusNotFound)
			return
		}
		_, _ = w.Write(certPEM)
		_, _ = w.Write(keyPEM)
	})
	port := freePort(t)
	loopback := reachability.Node{DNSName: "cloudfield.test", Addrs: []netip.Addr{netip.MustParseAddr("127.0.0.2")}}
	if startErr := gw.Start(ctx, servergw.Tailnet{Node: loopback, Port: port, Certs: reachability.NewTailscale(issuing)}); startErr != nil {
		t.Fatalf("Start: %v", startErr)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(certPEM)
	tlsClient := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "cloudfield.test", MinVersion: tls.VersionTLS12},
	}}
	resp, err := tlsClient.Get(fmt.Sprintf("https://127.0.0.2:%d/api/v1/capabilities", port))
	if err != nil {
		t.Fatalf("https capabilities: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.TLS == nil || resp.TLS.PeerCertificates[0].DNSNames[0] != "cloudfield.test" {
		t.Fatalf("https capabilities = %d over %+v", resp.StatusCode, resp.TLS)
	}

	// The tailnet dashboard is for a person's own machines: a request from
	// the server's own node is refused.
	ownNode := &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("127.0.0.2")}}
	ownClient := &http.Client{Transport: &http.Transport{
		DialContext:     ownNode.DialContext,
		TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "cloudfield.test", MinVersion: tls.VersionTLS12},
	}}
	resp, err = ownClient.Get(fmt.Sprintf("https://127.0.0.2:%d/api/v1/capabilities", port))
	if err != nil {
		t.Fatalf("own node capabilities: %v", err)
	}
	refusal = webgate.ErrorBody{}
	_ = json.NewDecoder(resp.Body).Decode(&refusal)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || refusal.Error == nil || refusal.Error.Code != protocol.CodeDenied ||
		!strings.HasPrefix(refusal.Error.Message, "the server's own tailnet node") {
		t.Fatalf("own node: status %d body %+v", resp.StatusCode, refusal.Error)
	}
	resp, err = ownClient.Get(fmt.Sprintf("https://127.0.0.2:%d/", port))
	if err != nil {
		t.Fatalf("own node page: %v", err)
	}
	ownPage, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || !strings.HasPrefix(string(ownPage), "the server's own tailnet node") {
		t.Fatalf("own node page: status %d body %q", resp.StatusCode, ownPage)
	}

	refusing := fakeTailscaled(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no certificate for this domain: HTTPS certificates are not enabled", http.StatusInternalServerError)
	})
	denied, err := servergw.New(servergw.Config{SSH: srv.ssh})
	if err != nil {
		t.Fatal(err)
	}
	err = denied.Start(ctx, servergw.Tailnet{Node: loopback, Port: freePort(t), Certs: reachability.NewTailscale(refusing)})
	if err == nil || !strings.Contains(err.Error(), "HTTPS certificates are not enabled") ||
		!strings.Contains(err.Error(), "enable MagicDNS and HTTPS certificates") {
		t.Fatalf("Start without a certificate = %v, want the refusal naming what to enable", err)
	}
	_ = denied.Close()

	_ = events.CloseNow()
	_ = gw.Close()
	stopServer()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("server.Run: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("server did not shut down")
	}
	verifyNoLeaks(t)
}

// TestIntegrationServerRunsWithoutTheDashboard starts a server whose
// tailnet dashboard cannot get its HTTPS certificate, as on a tailnet with
// HTTPS certificates disabled: SSH still serves, the edge agent still
// dials its edge, and server.info carries tailscaled's refusal and the fix.
// Once certificates are enabled, the dashboard starts without a restart.
func TestIntegrationServerRunsWithoutTheDashboard(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	rt, _, verifyNoLeaks := pickRuntime(t)
	whois := &stubWhoIs{}
	whois.set(sshd.WhoIsIdentity{Login: "ada@example.com", NodeID: "node-ada"}, nil)
	dataDir := filepath.Join(t.TempDir(), "data")
	webPort := freePort(t)
	srv, err := New(ctx, Config{
		DataDir: dataDir, Addr: "127.0.0.1:0", Runtime: rt, WhoIs: whois,
		WebPort: webPort, EdgeURL: fmt.Sprintf("http://127.0.0.1:%d", freePort(t)),
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	certPEM, keyPEM := selfSignedPair(t, "cloudfield.test")
	var certsEnabled atomic.Bool
	tailscaled := fakeTailscaled(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/localapi/v0/status":
			_, _ = io.WriteString(w, `{"Self":{"DNSName":"cloudfield.test.","TailscaleIPs":["127.0.0.2"]}}`)
		case certsEnabled.Load():
			_, _ = w.Write(certPEM)
			_, _ = w.Write(keyPEM)
		default:
			http.Error(w, "your Tailscale account does not support getting TLS certs", http.StatusInternalServerError)
		}
	})
	srv.tailnet.Certs = reachability.NewTailscale(tailscaled)
	addTailnetMember(ctx, t, srv, "Ada", "ada@example.com", domain.RoleSuperAdmin)
	runDone := make(chan error, 1)
	runCtx, stopServer := context.WithCancel(ctx)
	defer stopServer()
	go func() { runDone <- srv.Run(runCtx) }()

	client, err := dialNoAuth(waitSSHAddr(t, srv), "cloudfield", nil)
	if err != nil {
		t.Fatalf("ssh: %v", err)
	}
	defer func() { _ = client.Close() }()
	ctrl := openControl(t, client)
	var info protocol.ServerInfoResult
	for deadline := time.Now().Add(30 * time.Second); info.TailnetDashboardError == ""; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("server.info never reported the tailnet dashboard error")
		}
		if callErr := ctrl.Call(protocol.MethodServerInfo, struct{}{}, &info); callErr != nil {
			t.Fatalf("server.info: %v", callErr)
		}
	}
	if !strings.Contains(info.TailnetDashboardError, "your Tailscale account does not support getting TLS certs") ||
		!strings.Contains(info.TailnetDashboardError, "enable MagicDNS and HTTPS certificates") {
		t.Fatalf("tailnet_dashboard_error = %q, want tailscaled's refusal and the fix", info.TailnetDashboardError)
	}

	state := edgeagent.OpenState(dataDir)
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		status, ran, statusErr := state.Status()
		if statusErr != nil {
			t.Fatal(statusErr)
		}
		if ran && !status.Connected && strings.Contains(status.Error, "connection refused") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("edge status = %+v (ran %v), want a refused dial", status, ran)
		}
	}

	certsEnabled.Store(true)
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		var after protocol.ServerInfoResult
		if callErr := ctrl.Call(protocol.MethodServerInfo, struct{}{}, &after); callErr != nil {
			t.Fatalf("server.info: %v", callErr)
		}
		if after.TailnetDashboardError == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("tailnet_dashboard_error = %q after certificates were enabled, want it cleared", after.TailnetDashboardError)
		}
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(certPEM)
	tlsClient := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "cloudfield.test", MinVersion: tls.VersionTLS12},
	}}
	resp, err := tlsClient.Get(fmt.Sprintf("https://127.0.0.2:%d/api/v1/capabilities", webPort))
	if err != nil {
		t.Fatalf("https capabilities: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("https capabilities = %d", resp.StatusCode)
	}

	stopServer()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("server.Run: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("server did not shut down")
	}
	verifyNoLeaks(t)
}

func TestIntegrationServerGatewayHTTPSConfigImport(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	rt, _, verifyNoLeaks := pickRuntime(t)
	whois := &stubWhoIs{}
	whois.set(sshd.WhoIsIdentity{Login: "ada@example.com", NodeID: "node-ada"}, nil)
	dataDir := filepath.Join(t.TempDir(), "data")
	srv, err := New(ctx, Config{DataDir: dataDir, Addr: "127.0.0.1:0", Runtime: rt, WhoIs: whois})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	addTailnetMember(ctx, t, srv, "Ada", "ada@example.com", domain.RoleSuperAdmin)
	addTailnetMember(ctx, t, srv, "Bob", "bob@example.com", domain.RoleCollaborator)
	runDone := make(chan error, 1)
	runCtx, stopServer := context.WithCancel(ctx)
	defer stopServer()
	go func() { runDone <- srv.Run(runCtx) }()
	_ = waitSSHAddr(t, srv)

	gw, err := servergw.New(servergw.Config{SSH: srv.ssh})
	if err != nil {
		t.Fatalf("servergw.New: %v", err)
	}
	defer func() { _ = gw.Close() }()

	certPEM, keyPEM := selfSignedPair(t, "cloudfield.test")
	issuing := fakeTailscaled(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/localapi/v0/cert/cloudfield.test" || r.URL.Query().Get("type") != "pair" {
			http.Error(w, "unexpected certificate request", http.StatusNotFound)
			return
		}
		_, _ = w.Write(certPEM)
		_, _ = w.Write(keyPEM)
	})
	port := freePort(t)
	node := reachability.Node{
		DNSName: "cloudfield.test",
		Addrs:   []netip.Addr{netip.MustParseAddr("127.0.0.2")},
	}
	if startErr := gw.Start(ctx, servergw.Tailnet{
		Node: node, Port: port, Certs: reachability.NewTailscale(issuing),
	}); startErr != nil {
		t.Fatalf("gateway.Start: %v", startErr)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(certPEM)
	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{
			RootCAs: roots, ServerName: "cloudfield.test", MinVersion: tls.VersionTLS12,
		},
		ForceAttemptHTTP2: true,
	}}
	base := fmt.Sprintf("https://127.0.0.2:%d", port)

	resp, err := client.Get(base + "/api/v1/capabilities")
	if err != nil {
		t.Fatalf("capabilities: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ProtoMajor != 2 {
		t.Fatalf("capabilities = %d over %s, want 200 over HTTP/2", resp.StatusCode, resp.Proto)
	}
	// Advertising extended CONNECT would make browsers open WebSockets over
	// HTTP/2, which the /ws/ routes do not handle.
	raw, err := tls.Dial("tcp", fmt.Sprintf("127.0.0.2:%d", port), &tls.Config{
		RootCAs: roots, ServerName: "cloudfield.test", MinVersion: tls.VersionTLS12, NextProtos: []string{"h2"},
	})
	if err != nil {
		t.Fatalf("h2 dial: %v", err)
	}
	defer func() { _ = raw.Close() }()
	_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err = io.WriteString(raw, http2.ClientPreface); err != nil {
		t.Fatal(err)
	}
	framer := http2.NewFramer(raw, raw)
	if err = framer.WriteSettings(); err != nil {
		t.Fatal(err)
	}
	frame, err := framer.ReadFrame()
	if err != nil {
		t.Fatalf("h2 server settings: %v", err)
	}
	settings, ok := frame.(*http2.SettingsFrame)
	if !ok {
		t.Fatalf("first h2 frame = %T, want SETTINGS", frame)
	}
	if v, set := settings.Value(http2.SettingEnableConnectProtocol); set && v != 0 {
		t.Fatal("server advertises ENABLE_CONNECT_PROTOCOL")
	}
	events, _, err := websocket.Dial(ctx, "wss"+strings.TrimPrefix(base, "https")+"/ws/events", &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		t.Fatalf("wss events: %v", err)
	}
	defer func() { _ = events.CloseNow() }()
	if err = wsjson.Write(ctx, events, protocol.SubscribeRequest{}); err != nil {
		t.Fatal(err)
	}
	var subAck protocol.SubscribeResponse
	if err = wsjson.Read(ctx, events, &subAck); err != nil || !subAck.OK {
		t.Fatalf("wss subscribe ack = %+v (%v)", subAck, err)
	}

	var adaInfo protocol.ServerInfoResult
	if status := postJSONClient(t, client, base+"/api/v1/server.info", "", &adaInfo); status != http.StatusOK {
		t.Fatalf("Ada server.info status = %d", status)
	}
	if adaInfo.Member.ID == "" || adaInfo.Member.Role != string(domain.RoleSuperAdmin) {
		t.Fatalf("Ada server.info member = %+v", adaInfo.Member)
	}

	const fileBytes = 1 << 20
	first := bytes.Repeat([]byte("A"), fileBytes)
	second := bytes.Repeat([]byte("B"), fileBytes)
	importParams := protocol.ConfigImportParams{
		Harness: "claude",
		Files: []protocol.ConfigImportFile{
			{Path: "settings.json", ContentBase64: base64.StdEncoding.EncodeToString(first), Mode: 0o600},
			{Path: "nested/state.json", ContentBase64: base64.StdEncoding.EncodeToString(second), Mode: 0o644},
		},
	}
	importBody, err := json.Marshal(importParams)
	if err != nil {
		t.Fatalf("marshal config import: %v", err)
	}
	var imported protocol.ConfigImportResult
	if status := postJSONClient(t, client, base+"/api/v1/config.import", string(importBody), &imported); status != http.StatusOK {
		t.Fatalf("config.import status = %d", status)
	}
	if imported.Files != 2 || imported.Bytes != 2*fileBytes || len(imported.Excluded) != 0 {
		t.Fatalf("config.import result = %+v", imported)
	}

	home := filepath.Join(dataDir, "homes", adaInfo.Member.ID, ".claude")
	gotFirst, err := os.ReadFile(filepath.Join(home, "settings.json"))
	if err != nil {
		t.Fatalf("read persisted settings: %v", err)
	}
	gotSecond, err := os.ReadFile(filepath.Join(home, "nested", "state.json"))
	if err != nil {
		t.Fatalf("read persisted nested state: %v", err)
	}
	if !bytes.Equal(gotFirst, first) || !bytes.Equal(gotSecond, second) {
		t.Fatal("persisted config bytes differ from the imported files")
	}

	quoted := strings.Repeat("\"", 512<<10)
	writeBody, err := json.Marshal(protocol.ConfigWriteParams{
		Harness: "claude", Path: "quoted.md", Content: quoted,
	})
	if err != nil {
		t.Fatalf("marshal escaped config: %v", err)
	}
	var written protocol.ConfigFileReadResult
	if status := postJSONClient(t, client, base+"/api/v1/config.write", string(writeBody), &written); status != http.StatusOK {
		t.Fatalf("escaped config.write status = %d", status)
	}
	persistedQuoted, err := os.ReadFile(filepath.Join(home, "quoted.md"))
	if err != nil || string(persistedQuoted) != quoted {
		t.Fatalf("escaped config persistence: bytes=%d err=%v", len(persistedQuoted), err)
	}

	whois.set(sshd.WhoIsIdentity{Login: "bob@example.com", NodeID: "node-bob"}, nil)
	var bobInfo protocol.ServerInfoResult
	if status := postJSONClient(t, client, base+"/api/v1/server.info", "", &bobInfo); status != http.StatusOK {
		t.Fatalf("Bob server.info status = %d", status)
	}
	if bobInfo.Member.ID == "" || bobInfo.Member.ID == adaInfo.Member.ID {
		t.Fatalf("Bob member = %+v, want an isolated member", bobInfo.Member)
	}
	var refusal webgate.ErrorBody
	readParams := `{"harness":"claude","path":"settings.json"}`
	if status := postJSONClient(t, client, base+"/api/v1/config.read", readParams, &refusal); status != http.StatusNotFound ||
		refusal.Error == nil || refusal.Error.Code != protocol.CodeNotFound {
		t.Fatalf("Bob config.read status = %d body = %+v", status, refusal)
	}

	whois.set(sshd.WhoIsIdentity{Login: "ada@example.com", NodeID: "node-ada"}, nil)
	var read protocol.ConfigFileReadResult
	if status := postJSONClient(t, client, base+"/api/v1/config.read", readParams, &read); status != http.StatusOK {
		t.Fatalf("Ada config.read status = %d", status)
	}
	if read.Size != int64(fileBytes) || read.Truncated || read.Content != string(first) {
		t.Fatalf("Ada config.read metadata = size %d truncated %t content length %d", read.Size, read.Truncated, len(read.Content))
	}

	// The operator's off switch has to leave the dashboard reachable.
	t.Setenv("GODEBUG", "http2server=0")
	gwOff, err := servergw.New(servergw.Config{SSH: srv.ssh})
	if err != nil {
		t.Fatalf("servergw.New: %v", err)
	}
	defer func() { _ = gwOff.Close() }()
	portOff := freePort(t)
	if err = gwOff.Start(ctx, servergw.Tailnet{
		Node: node, Port: portOff, Certs: reachability.NewTailscale(issuing),
	}); err != nil {
		t.Fatalf("gateway.Start with http2server=0: %v", err)
	}
	resp, err = client.Get(fmt.Sprintf("https://127.0.0.2:%d/api/v1/capabilities", portOff))
	if err != nil {
		t.Fatalf("capabilities with http2server=0: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ProtoMajor != 1 {
		t.Fatalf("capabilities with http2server=0 = %d over %s, want 200 over HTTP/1.1", resp.StatusCode, resp.Proto)
	}

	_ = gwOff.Close()
	_ = gw.Close()
	stopServer()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("server.Run: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("server did not shut down")
	}
	verifyNoLeaks(t)
}

// addTailnetMember adds a member set up on the tailnet before GitHub
// sign-in, whose tailnet login signs them in.
func addTailnetMember(ctx context.Context, t *testing.T, srv *Server, name, login string, role domain.Role) {
	t.Helper()
	if err := srv.Store().CreateMember(ctx, &domain.Member{DisplayName: name, TailnetLogin: login, Color: "#3cb44b", Role: role}); err != nil {
		t.Fatal(err)
	}
}

func getJSON(t *testing.T, url string, v any) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatalf("GET %s: decode: %v", url, err)
	}
	return resp.StatusCode
}

func postJSON(t *testing.T, url, body string, v any) int {
	t.Helper()
	return postJSONClient(t, http.DefaultClient, url, body, v)
}

func postJSONClient(t *testing.T, client *http.Client, url, body string, v any) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("POST %s: decode %s: %v", url, raw, err)
	}
	return resp.StatusCode
}

func dialWS(t *testing.T, ctx context.Context, base, path string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+path, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", path, err)
	}
	conn.SetReadLimit(1 << 20)
	return conn
}

func waitWireEvent(t *testing.T, ctx context.Context, incoming <-chan protocol.Event, failures <-chan error, desc string, pred func(protocol.Event) bool) {
	t.Helper()
	for {
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", desc, ctx.Err())
		case err := <-failures:
			t.Fatalf("event stream ended waiting for %s: %v", desc, err)
		case ev := <-incoming:
			if pred(ev) {
				return
			}
		}
	}
}

func waitTerminalOutput(t *testing.T, ctx context.Context, conn *websocket.Conn, output *bytes.Buffer, substr string) {
	t.Helper()
	for !strings.Contains(output.String(), substr) {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("attach ended before %q: %v (output %q)", substr, err, output.String())
		}
		if typ == websocket.MessageBinary {
			output.Write(data)
		}
	}
}

// fakeTailscaled serves handler on a unix socket the way tailscaled's
// LocalAPI does, returning the socket path.
func fakeTailscaled(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "ts.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

func selfSignedPair(t *testing.T, name string) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: name},
		DNSNames:              []string{name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}
