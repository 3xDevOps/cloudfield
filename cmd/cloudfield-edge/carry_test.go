package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	edgeagent "github.com/cloudfield-ai/cloudfield/internal/edge/agent"
	edgeclient "github.com/cloudfield-ai/cloudfield/internal/edge/client"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	edge "github.com/cloudfield-ai/cloudfield/internal/edge/service"
	edgestore "github.com/cloudfield-ai/cloudfield/internal/edge/store"
)

// echoSSH stands in for the server's sshd behind its edge agent: it
// greets a relayed connection as sshd does and echoes what it reads, and
// its directory names member.
type echoSSH struct{ member edgeproto.Account }

const echoBanner = "SSH-2.0-echo\r\n"

func (echoSSH) ServeEdgeConn(_ context.Context, nc net.Conn, _ edgeproto.Grant) {
	if _, err := io.WriteString(nc, echoBanner); err == nil {
		_, _ = io.Copy(nc, nc)
	}
}

func (echoSSH) ServeEdgeClaim(context.Context, net.Conn, edgeproto.Grant, func(string, func(string, string, func() error) error) error) {
}
func (echoSSH) EdgeAccountDeleted(context.Context, string, string) error { return nil }
func (s echoSSH) EdgeDirectory(context.Context) ([]edgeproto.DirectoryEntry, error) {
	return []edgeproto.DirectoryEntry{{Kind: edgeproto.EntryMember, Provider: s.member.Provider, Subject: s.member.Subject, Role: "admin"}}, nil
}
func (echoSSH) EdgeDirectoryChanged() <-chan struct{} { return nil }

func (echoSSH) EdgeConnOpening() func() { return func() {} }

// freeAddr is an address on the loopback host that nothing listens on
// now.
func freeAddr(t *testing.T, host string) string {
	t.Helper()
	ln, err := net.Listen("tcp", host+":0")
	if err != nil {
		t.Skipf("%s is not a loopback address on this host: %v", host, err)
	}
	defer ln.Close() //nolint:errcheck // only its address is wanted
	return ln.Addr().String()
}

// metricLine reports whether the /metrics at addr has line.
func metricLine(t *testing.T, addr, line string) bool {
	t.Helper()
	resp, err := http.Get("http://" + addr + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // read-only
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains("\n"+string(body), "\n"+line+"\n")
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within 30s", what)
		}
	}
}

// TestServeHandsConnectionsToRelayProcesses runs one cloudfield-edge serve
// and two cloudfield-edge relay processes, a server's edge agent and the
// client's edge dialer. The server chooses one relay, then the other, and
// a connection of the client goes through each: the relay process copies
// its bytes, and the edge process counts the hand-off and holds the
// connection.
//
// The edge is reached through a proxy that holds its info answers back,
// so the server finds a relay faster. Which of two relays on one machine
// is faster is chance, so the server enrolls until it chose the one the
// test wants.
func TestServeHandsConnectionsToRelayProcesses(t *testing.T) {
	empty, data := t.TempDir(), filepath.Join(t.TempDir(), "data")
	secretFile := filepath.Join(t.TempDir(), "github-client-secret")
	if err := os.WriteFile(secretFile, []byte(fakeSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var target url.URL
	front := httptest.NewUnstartedServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		if r.In.URL.Path == edgeproto.PathEdgeInfo {
			time.Sleep(200 * time.Millisecond)
		}
		r.SetURL(&target)
		r.Out.Host = r.In.Host
	}})
	port := front.Listener.Addr().(*net.TCPAddr).Port
	signinOrigin, relayOrigin := fmt.Sprintf("http://localhost:%d", port), fmt.Sprintf("http://127.0.0.1:%d", port)

	// The edge's key and what a sign-in and a claim leave in its store.
	// The server holds no owner of its own, so it reports itself
	// ownerless when it enrolls; its directory is what admits the account.
	svc, err := edge.New(edge.Config{DataDir: data, SigninOrigin: signinOrigin, RelayOrigin: relayOrigin,
		GitHub: &edge.OAuthApp{ClientID: "fake-client-id", ClientSecret: fakeSecret}})
	if err != nil {
		t.Fatal(err)
	}
	pub := svc.EdgeKey()
	if err = svc.Close(); err != nil {
		t.Fatal(err)
	}
	_, hostPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	hostKey, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	serverID := edgeproto.ServerID(hostKey.PublicKey())
	account := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1001", Login: "alice", Email: "alice@example.test", Name: "alice"}
	st, err := edgestore.Open(filepath.Join(data, "edge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close() //nolint:errcheck // test store handle
	accountID, err := st.SignIn(t.Context(), account, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err = st.RecordClaim(t.Context(), serverID, "devbox", edgeproto.PolicyAccount, edgeproto.AccountPrincipal(account), edgestore.Enrollment{}, time.Now(), false); err != nil {
		t.Fatal(err)
	}

	type relayProc struct {
		origin string
		proc   *edgeProc
	}
	var relays []relayProc
	// A regional relay is on a host of its own, never one of the edge's.
	for _, host := range []string{"127.0.0.2", "127.0.0.3"} {
		addr := freeAddr(t, host)
		cmd := relayCommand(filepath.Join(t.TempDir(), "data"), empty, pub)
		cmd.Env = append(cmd.Env, "CLOUDFIELD_EDGE_DEV_LISTEN="+addr, "CLOUDFIELD_EDGE_REGIONAL_ORIGIN=http://"+addr)
		relays = append(relays, relayProc{"http://" + addr, startEdgeCommand(t, cmd)})
	}
	serve := serveCommand(data, empty, secretFile)
	serve.Env = append(serve.Env, "CLOUDFIELD_EDGE_SIGNIN_ORIGIN="+signinOrigin, "CLOUDFIELD_EDGE_RELAY_ORIGIN="+relayOrigin,
		"CLOUDFIELD_EDGE_REGIONAL_RELAYS="+relays[0].origin+","+relays[1].origin)
	central := startEdgeCommand(t, serve)
	target = url.URL{Scheme: "http", Host: central.listen}
	front.Start()
	defer front.Close()

	// regional is a relay as `cloudfield-edge relays list --json` shows it.
	regional := func(origin string) (state string, servers int) {
		out, lerr := edgeCommand(empty, []string{"CLOUDFIELD_EDGE_METRICS_LISTEN=" + central.metrics}, "relays", "list", "--json").Output()
		if lerr != nil {
			t.Fatalf("relays list: %v", lerr)
		}
		var list []struct {
			Origin, State string
			Servers       int
		}
		if lerr = json.Unmarshal(out, &list); lerr != nil {
			t.Fatalf("relays list: %v\n%s", lerr, out)
		}
		for _, g := range list {
			if g.Origin == origin {
				return g.State, g.Servers
			}
		}
		t.Fatalf("relays list lacks %s:\n%s", origin, out)
		return "", 0
	}
	for _, g := range relays {
		waitFor(t, "the edge finding "+g.origin+" up", func() bool { state, _ := regional(g.origin); return state == "up" })
	}

	// The client signs in as `cloudfield login` does; the store approves the
	// code in place of the person at the sign-in page.
	clientDir := filepath.Join(t.TempDir(), "cloudfield")
	client, err := edgeclient.New(clientDir, relayOrigin)
	if err != nil {
		t.Fatal(err)
	}
	login, err := client.StartLogin(t.Context(), "laptop")
	if err != nil {
		t.Fatal(err)
	}
	code := strings.ToUpper(strings.ReplaceAll(login.UserCode, "-", ""))
	if err = st.DecideDeviceAuth(t.Context(), edgeproto.HashToken(code), accountID, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err = client.Wait(t.Context(), login); err != nil {
		t.Fatal(err)
	}

	serverDir := t.TempDir()
	// enrollUntil runs the server's agent until it chose the relay at
	// origin and the edge holds that choice, and returns what stops it.
	enrollUntil := func(origin string) (stop func()) {
		for range 40 {
			agent, aerr := edgeagent.New(edgeagent.Config{EdgeURL: relayOrigin, DataDir: serverDir, HostKey: hostKey, SSH: echoSSH{account}})
			if aerr != nil {
				t.Fatal(aerr)
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() {
				agent.Run(ctx)
				close(done)
			}()
			stop = func() {
				cancel()
				<-done
			}
			var chose string
			waitFor(t, "the server measuring the relays", func() bool {
				status, _, serr := edgeagent.OpenState(serverDir).Status()
				if serr != nil || !status.Connected || status.Regional == nil {
					return false
				}
				chose = status.Regional.Relay
				return true
			})
			if chose == origin {
				waitFor(t, "the edge holding the server's choice", func() bool { _, servers := regional(origin); return servers == 1 })
				return stop
			}
			stop()
		}
		t.Fatalf("the server never chose %s", origin)
		return nil
	}

	for _, g := range relays {
		stop := enrollUntil(g.origin)
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		conn, derr := client.Dial(ctx, serverID)
		cancel()
		if derr != nil {
			t.Fatalf("connection through %s: %v\n%s", g.origin, derr, central.stderr.String())
		}
		if conn.Fallback != nil {
			t.Fatalf("connection through %s fell back to the edge: %v", g.origin, conn.Fallback)
		}
		const msg = "through the relay\n"
		got := make([]byte, len(echoBanner)+len(msg))
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
		if _, err = io.WriteString(conn, msg); err == nil {
			_, err = io.ReadFull(conn, got)
		}
		if err != nil || string(got) != echoBanner+msg {
			t.Fatalf("through %s: read %q, %v", g.origin, got, err)
		}
		if !metricLine(t, g.proc.metrics, "cloudfield_edge_splices 1") || metricLine(t, g.proc.metrics, "cloudfield_edge_relayed_bytes_total 0") {
			t.Errorf("the relay at %s does not carry the connection", g.origin)
		}
		for _, line := range []string{
			`cloudfield_edge_carried_connections{relay="` + g.origin + `"} 1`,
			`cloudfield_edge_handoffs_total{relay="` + g.origin + `"} 1`,
			"cloudfield_edge_splices 0",
			"cloudfield_edge_relayed_bytes_total 0",
		} {
			if !metricLine(t, central.metrics, line) {
				t.Errorf("the edge's metrics lack %s", line)
			}
		}
		_ = conn.Close()
		stop()
		waitFor(t, "the relay at "+g.origin+" ending the copy", func() bool { return metricLine(t, g.proc.metrics, "cloudfield_edge_splices 0") })
	}
	for _, g := range relays {
		g.proc.stop(t)
	}
	central.stop(t)
}
