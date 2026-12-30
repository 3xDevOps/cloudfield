package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"

	edgeclient "github.com/cloudfield-ai/cloudfield/internal/edge/client"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/testhome"
)

// edgeWorld is a signed-in client machine and a server it reaches: host is
// the server's host key, device the client's device key.
type edgeWorld struct {
	host   ssh.Signer
	device ssh.PublicKey
	token  string
	// refusal, when set, is the banner the server refuses every key with.
	refusal string
	// user is the SSH user name the device key last signed in as.
	user atomic.Value
}

// newEdgeWorld isolates the config directory and creates the device key.
func newEdgeWorld(t *testing.T) *edgeWorld {
	t.Helper()
	testhome.Isolate(t)
	dir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := edgeclient.EnsureDeviceKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	host, err := ssh.NewSignerFromKey(testhome.Ed25519Key(t))
	if err != nil {
		t.Fatal(err)
	}
	return &edgeWorld{host: host, device: signer.PublicKey(), token: edgeproto.NewToken()}
}

func (w *edgeWorld) serverID() string { return edgeproto.ServerID(w.host.PublicKey()) }

// serve runs the server's side of one SSH connection: it admits only the
// device key and answers an exec with "ran: <command>", then echoes stdin
// and exits with status 3.
func (w *edgeWorld) serve(nc net.Conn) {
	conf := &ssh.ServerConfig{
		PublicKeyCallback: func(cm ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if w.refusal != "" {
				return nil, &ssh.BannerError{Err: errors.New("refused"), Message: w.refusal}
			}
			if bytes.Equal(key.Marshal(), w.device.Marshal()) {
				w.user.Store(cm.User())
				return nil, nil
			}
			return nil, errors.New("unknown key")
		},
	}
	conf.AddHostKey(w.host)
	sc, chans, reqs, err := ssh.NewServerConn(nc, conf)
	if err != nil {
		_ = nc.Close()
		return
	}
	defer func() { _ = sc.Close() }()
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		ch, creqs, err := nch.Accept()
		if err != nil {
			return
		}
		go func() {
			for req := range creqs {
				var p struct{ Command string }
				if req.Type != "exec" || ssh.Unmarshal(req.Payload, &p) != nil {
					_ = req.Reply(false, nil)
					continue
				}
				_ = req.Reply(true, nil)
				_, _ = fmt.Fprintf(ch, "ran: %s\n", p.Command)
				_, _ = io.Copy(ch, ch)
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{3}))
				_ = ch.Close()
			}
		}()
	}
}

// listen serves SSH on a loopback address with the world's host key.
func (w *edgeWorld) listen(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			nc, err := l.Accept()
			if err != nil {
				return
			}
			go w.serve(nc)
		}
	}()
	return l.Addr().String()
}

// fakeEdge relays /v1/connect/<id> for a signed-in device straight into
// the world's SSH server, or refuses with refusal when it is set.
type fakeEdge struct {
	*httptest.Server
	hits atomic.Int32
}

func (w *edgeWorld) edge(t *testing.T, refusal edgeproto.Refusal) *fakeEdge {
	t.Helper()
	e := &fakeEdge{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+edgeproto.PathConnect, func(rw http.ResponseWriter, r *http.Request) {
		e.hits.Add(1)
		refused := refusal
		if r.Header.Get("Authorization") != "Bearer "+w.token {
			refused = edgeproto.RefusalTokenRequired
		}
		if refused != "" {
			rw.WriteHeader(refused.Status())
			_ = json.NewEncoder(rw).Encode(edgeproto.ErrorBody{Error: string(refused)})
			return
		}
		ws, err := websocket.Accept(rw, r, nil)
		if err != nil {
			return
		}
		w.serve(websocket.NetConn(context.Background(), ws, websocket.MessageBinary))
	})
	e.Server = httptest.NewServer(mux)
	t.Cleanup(e.Close)
	return e
}

// closedAddr is a loopback address nothing listens on.
func closedAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

func TestDialLinkedPinsHostKeyOnDirectPath(t *testing.T) {
	w := newEdgeWorld(t)
	addr := w.listen(t)
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	conn, err := Dial(Config{Addr: addr, ServerID: w.serverID(), KnownHosts: knownHosts})
	if err != nil {
		t.Fatalf("Dial with the right server id: %v", err)
	}
	_ = conn.Close()
	if _, statErr := os.Stat(knownHosts); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("an edge link touched known_hosts: %v", statErr)
	}

	other := edgeproto.ServerID(mustSigner(t).PublicKey())
	_, err = Dial(Config{Addr: addr, ServerID: other, KnownHosts: knownHosts})
	if err == nil || !strings.Contains(err.Error(), "not the linked server "+other) {
		t.Fatalf("Dial with another server id = %v, want the host key refused", err)
	}
}

func TestDialLinkedPinsHostKeyOnEdgePath(t *testing.T) {
	w := newEdgeWorld(t)
	edge := w.edge(t, "")
	w.signIn(t, edge.URL)
	conn, err := Dial(Config{EdgeURL: edge.URL, ServerID: w.serverID()})
	if err != nil {
		t.Fatalf("Dial through the edge: %v", err)
	}
	_ = conn.Close()

	other := edgeproto.ServerID(mustSigner(t).PublicKey())
	_, err = Dial(Config{EdgeURL: edge.URL, ServerID: other})
	if err == nil || !strings.Contains(err.Error(), "not the linked server "+other) {
		t.Fatalf("Dial through the edge with another server id = %v, want the host key refused", err)
	}
}

func TestDialLinkedTriesAddressBeforeEdge(t *testing.T) {
	w := newEdgeWorld(t)
	edge := w.edge(t, "")
	w.signIn(t, edge.URL)

	conn, err := Dial(Config{Addr: w.listen(t), EdgeURL: edge.URL, ServerID: w.serverID()})
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if n := edge.hits.Load(); n != 0 {
		t.Fatalf("the edge was dialed %d times while the address answered", n)
	}

	conn, err = Dial(Config{Addr: closedAddr(t), EdgeURL: edge.URL, ServerID: w.serverID()})
	if err != nil {
		t.Fatalf("Dial with a dead address: %v", err)
	}
	_ = conn.Close()
	if n := edge.hits.Load(); n != 1 {
		t.Fatalf("the edge was dialed %d times after the address failed, want 1", n)
	}
}

// A link with no address tries the one its server announced on the
// tailnet first, as the device user, which a tailnet login bound to
// another member never signs in; off the tailnet, or where the address
// accepts and never answers, that fails within tailnetTimeout without a
// word and the edge takes over.
func TestDialLinkedTriesTheTailnetAddressBeforeEdge(t *testing.T) {
	w := newEdgeWorld(t)
	edge := w.edge(t, "")
	w.signIn(t, edge.URL)

	conn, err := Dial(Config{TailnetAddr: w.listen(t), EdgeURL: edge.URL, ServerID: w.serverID()})
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if n := edge.hits.Load(); n != 0 {
		t.Fatalf("the edge was dialed %d times while the tailnet address answered", n)
	}
	if user := w.user.Load(); user != protocol.DeviceUser {
		t.Fatalf("the device signed in over the tailnet as user %q, want %q", user, protocol.DeviceUser)
	}

	stderr := captureStderr(t)
	conn, err = Dial(Config{TailnetAddr: closedAddr(t), EdgeURL: edge.URL, ServerID: w.serverID()})
	out := stderr()
	if err != nil {
		t.Fatalf("Dial off the tailnet: %v", err)
	}
	_ = conn.Close()
	if n := edge.hits.Load(); n != 1 || out != "" {
		t.Fatalf("the edge was dialed %d times after the tailnet address failed, want 1, and stderr %q, want none", n, out)
	}

	// The kernel completes the connect; nothing accepts it or speaks SSH.
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = silent.Close() })
	start := time.Now()
	conn, err = Dial(Config{TailnetAddr: silent.Addr().String(), EdgeURL: edge.URL, ServerID: w.serverID()})
	if err != nil {
		t.Fatalf("Dial with a tailnet address that never answers: %v", err)
	}
	_ = conn.Close()
	if took := time.Since(start); took > handshakeTimeout/2 || edge.hits.Load() != 2 {
		t.Fatalf("reached the edge after %v, %d edge dials; want it within tailnetTimeout (%v)", took, edge.hits.Load(), tailnetTimeout)
	}
}

func TestDialLinkedReportsDirectFailureWhenEdgeAnswers(t *testing.T) {
	w := newEdgeWorld(t)
	edge := w.edge(t, "")
	w.signIn(t, edge.URL)
	impostor := &edgeWorld{host: mustSigner(t), device: w.device}
	addr := impostor.listen(t)
	stderr := captureStderr(t)
	conn, err := Dial(Config{Addr: addr, EdgeURL: edge.URL, ServerID: w.serverID()})
	out := stderr()
	if err != nil {
		t.Fatalf("Dial with an impostor at the address: %v", err)
	}
	_ = conn.Close()
	for _, want := range []string{addr, "not the linked server " + w.serverID(), "through " + edge.URL} {
		if !strings.Contains(out, want) {
			t.Fatalf("stderr %q lacks %q", out, want)
		}
	}
}

// An older server's direct path refuses a device the edge admits until it
// is approved; the approval demand is noise on every command then, and
// the whole refusal when the edge fails too.
func TestDialLinkedKeepsDirectRefusalBannerForFailure(t *testing.T) {
	for name, approval := range map[string]string{
		"structured": (&edgeproto.Refused{Kind: edgeproto.RefusedDevicePending, Device: "laptop", Account: "github account octo",
			Registered: true, Direct: true, ApprovalCode: "ABCD-EFGH"}).Banner(),
		"older server": "device \"laptop\" is not approved. Approve it:\n  cloudfield device approve ABCD-EFGH\n",
	} {
		t.Run(name, func(t *testing.T) {
			w := newEdgeWorld(t)
			addr := (&edgeWorld{host: w.host, device: w.device, refusal: approval}).listen(t)
			edge := w.edge(t, "")
			w.signIn(t, edge.URL)
			stderr := captureStderr(t)
			conn, err := Dial(Config{Addr: addr, EdgeURL: edge.URL, ServerID: w.serverID()})
			out := stderr()
			if err != nil {
				t.Fatalf("Dial with the address refusing the device: %v", err)
			}
			_ = conn.Close()
			if !strings.Contains(out, addr) || !strings.Contains(out, "through "+edge.URL) {
				t.Fatalf("stderr %q lacks the address or the edge", out)
			}
			if strings.Contains(out, "device approve ABCD-EFGH") {
				t.Fatalf("stderr %q repeats the refusal banner though the edge admitted the device", out)
			}

			down := w.edge(t, edgeproto.RefusalNotConnected)
			_, err = Dial(Config{Addr: addr, EdgeURL: down.URL, ServerID: w.serverID()})
			if err == nil || !strings.Contains(err.Error(), "device approve ABCD-EFGH") {
				t.Fatalf("Dial with both paths refused = %v, want the server's banner", err)
			}
		})
	}
}

// A direct refusal for the device's lease is shown whole, beside the edge
// that carried the connection instead and so renewed it; without an edge
// it is the error.
func TestDialLinkedShowsTheLeaseRefusal(t *testing.T) {
	old := selfCommand
	selfCommand = func() string { return "cfd" }
	t.Cleanup(func() { selfCommand = old })
	w := newEdgeWorld(t)
	lease := &edgeproto.Refused{Kind: edgeproto.RefusedDeviceLease, Device: "laptop", Refusal: edgeproto.Refusal(
		`the edge has not vouched for device "laptop" in the last 24 hours (last at 2026-01-02T03:04:05Z), so this server admits it ` +
			"only through the edge until it connects through the edge again; to do that now, run: cloudfield link " + w.serverID())}
	addr := (&edgeWorld{host: w.host, device: w.device, refusal: lease.Banner()}).listen(t)
	edge := w.edge(t, "")
	w.signIn(t, edge.URL)
	stderr := captureStderr(t)
	conn, err := Dial(Config{Addr: addr, EdgeURL: edge.URL, ServerID: w.serverID()})
	out := stderr()
	if err != nil {
		t.Fatalf("Dial with the address refusing the lease: %v", err)
	}
	_ = conn.Close()
	want := fmt.Sprintf("cfd: %s refused this device's lease for direct connections: %s\n"+
		"cfd: reached server %s through %s instead, which renews the lease\n", addr, lease.Refusal, w.serverID(), edge.URL)
	if out != want {
		t.Fatalf("stderr = %q, want %q", out, want)
	}

	_, err = Dial(Config{Addr: addr, ServerID: w.serverID()})
	if err == nil || err.Error() != string(lease.Refusal) {
		t.Fatalf("Dial with no edge = %v, want the refusal %q", err, lease.Refusal)
	}
}

func TestDialLinkedReportsBothCauses(t *testing.T) {
	w := newEdgeWorld(t)
	edge := w.edge(t, edgeproto.RefusalNotConnected)
	w.signIn(t, edge.URL)
	dead := closedAddr(t)
	_, err := Dial(Config{Addr: dead, EdgeURL: edge.URL, ServerID: w.serverID()})
	if err == nil {
		t.Fatal("Dial succeeded with both paths down")
	}
	msg := err.Error()
	for _, want := range []string{"dial " + dead, string(edgeproto.RefusalNotConnected), strings.TrimPrefix(edge.URL, "http://")} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error %q lacks %q", msg, want)
		}
	}
}

func TestDialLinkedRefusesWrongKeyOnBothPaths(t *testing.T) {
	w := newEdgeWorld(t)
	edge := w.edge(t, "")
	w.signIn(t, edge.URL)
	other := edgeproto.ServerID(mustSigner(t).PublicKey())
	_, err := Dial(Config{Addr: w.listen(t), EdgeURL: edge.URL, ServerID: other})
	if err == nil {
		t.Fatal("Dial accepted a host key that is not the linked server")
	}
	if n := strings.Count(err.Error(), "not the linked server "+other); n != 2 {
		t.Fatalf("error %q names the refused key %d times, want once per path", err, n)
	}
}

// Every failure through the edge names the layer that failed, the server
// dialed, the edge host and the signed-in account; an edge answering 409
// for a connected server it holds as unclaimed is the server's
// registration, not this device's authorization.
func TestDialLinkedNamesTheFailedLayer(t *testing.T) {
	cases := []struct {
		refusal edgeproto.Refusal
		banner  bool
		layer   string
	}{
		{refusal: edgeproto.RefusalNotClaimed, layer: LayerRegistration},
		{refusal: edgeproto.RefusalNotConnected, layer: LayerRegistration},
		{refusal: edgeproto.RefusalUnknownServer, layer: LayerRegistration},
		{refusal: edgeproto.RefusalNotAttached, layer: LayerRegistration},
		{refusal: edgeproto.RefusalTokenRevoked, layer: LayerAuthorization},
		{refusal: edgeproto.RefusalNotMember, layer: LayerAuthorization},
		{refusal: edgeproto.RefusalConnLimit, layer: LayerClientEdge},
		{banner: true, layer: LayerAuthorization},
	}
	for _, c := range cases {
		t.Run(string(c.refusal)+c.layer, func(t *testing.T) {
			w := newEdgeWorld(t)
			if c.banner {
				w.refusal = (&edgeproto.Refused{Kind: edgeproto.RefusedDeviceRevoked, Device: "laptop"}).Banner()
			}
			edge := w.edge(t, c.refusal)
			w.signIn(t, edge.URL)
			_, err := DialLinked(context.Background(), Config{ServerID: w.serverID(), EdgeURL: edge.URL})
			var path *EdgePathError
			if !errors.As(err, &path) {
				t.Fatalf("DialLinked = %v, want an *EdgePathError", err)
			}
			if path.Layer != c.layer || path.ServerID != w.serverID() || path.Edge != strings.TrimPrefix(edge.URL, "http://") ||
				path.Account != "github account octo" {
				t.Fatalf("DialLinked failed with %+v, want layer %s: %v", *path, c.layer, err)
			}
		})
	}
	w := newEdgeWorld(t)
	_, err := DialLinked(context.Background(), Config{ServerID: w.serverID(), EdgeURL: "http://" + closedAddr(t)})
	var path *EdgePathError
	if !errors.As(err, &path) || path.Layer != LayerAuthorization || path.Account != "" {
		t.Fatalf("not signed in: %v", err)
	}
	down := "http://" + closedAddr(t)
	w.signIn(t, down)
	_, err = DialLinked(context.Background(), Config{ServerID: w.serverID(), EdgeURL: down})
	if !errors.As(err, &path) || path.Layer != LayerClientEdge {
		t.Fatalf("edge down: %v", err)
	}
	for _, status := range []int{http.StatusFound, http.StatusForbidden, http.StatusNotFound,
		http.StatusProxyAuthRequired, http.StatusTooManyRequests} {
		between := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			rw.Header().Set("Location", "http://portal.example.test/")
			rw.WriteHeader(status)
			_, _ = rw.Write([]byte("<html>sign in to the network</html>"))
		}))
		t.Cleanup(between.Close)
		w.signIn(t, between.URL)
		_, err = DialLinked(context.Background(), Config{ServerID: w.serverID(), EdgeURL: between.URL})
		if !errors.As(err, &path) || path.Layer != LayerClientEdge {
			t.Fatalf("HTTP %d from something in between: %v", status, err)
		}
	}
}

// relayFirstEdge is an edge that answers a connect request asking for a
// regional relay with a route to relay, counted in asked, and hands any
// other request to then.
func relayFirstEdge(t *testing.T, relay string, asked *atomic.Int32, then http.HandlerFunc) *httptest.Server {
	t.Helper()
	now := time.Now()
	pass, err := edgeproto.SignRegionalPass(testhome.Ed25519Key(t), edgeproto.RegionalPass{
		Relay: relay, ConnID: edgeproto.NewConnID(), Side: edgeproto.SideClient, IssuedAt: now, ExpiresAt: now.Add(edgeproto.GrantTTL)})
	if err != nil {
		t.Fatal(err)
	}
	e := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get(edgeproto.HeaderRegionalRelay) != edgeproto.RegionalRelayAccept {
			then(rw, r)
			return
		}
		asked.Add(1)
		rw.Header().Set(edgeproto.HeaderVersion, strconv.Itoa(edgeproto.Version))
		rw.Header().Set(edgeproto.HeaderRegionalRelay, relay)
		rw.Header().Set(edgeproto.HeaderRegionalPass, pass)
		rw.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(e.Close)
	return e
}

// When the regional relay the edge names fails, the link comes through the
// edge and says why on stderr, also when the server then refuses the
// device; the next connection asks for no relay, so it neither waits for
// one nor says it again.
func TestDialLinkedReportsARegionalRelayFailure(t *testing.T) {
	for name, refusal := range map[string]string{"server admits": "", "server refuses": "this device is not admitted"} {
		t.Run(name, func(t *testing.T) {
			w := newEdgeWorld(t)
			w.refusal = refusal
			relay := closedAddr(t)
			var asked atomic.Int32
			edge := relayFirstEdge(t, "http://"+relay, &asked, func(rw http.ResponseWriter, r *http.Request) {
				ws, err := websocket.Accept(rw, r, nil)
				if err == nil {
					w.serve(websocket.NetConn(context.Background(), ws, websocket.MessageBinary))
				}
			})
			w.signIn(t, edge.URL)
			cfg := Config{EdgeURL: edge.URL, ServerID: w.serverID()}
			dial := func() string {
				stderr := captureStderr(t)
				conn, err := Dial(cfg)
				out := stderr()
				if (err == nil) != (refusal == "") {
					t.Fatalf("Dial with the relay down = %v, want an error only when the server refuses", err)
				}
				if err == nil {
					_ = conn.Close()
				}
				return out
			}
			out := dial()
			first := fmt.Sprintf("cloudfield: connect to server %s through a regional relay: %s: ", w.serverID(), relay)
			last := fmt.Sprintf("\ncloudfield: reached server %s through %s instead\n", w.serverID(), strings.TrimPrefix(edge.URL, "http://"))
			if !strings.HasPrefix(out, first) || !strings.HasSuffix(out, last) || strings.Count(out, "\n") != 2 {
				t.Fatalf("stderr = %q, want the relay's failure, then the edge that carried the connection", out)
			}
			if out = dial(); out != "" || asked.Load() != 1 {
				t.Fatalf("the next connection asked for a relay %d times in all and said %q, want once and nothing", asked.Load(), out)
			}
		})
	}
}

// When the regional relay and then the edge fail, the failed layer is the
// edge's failure and the error names the relay's: an edge that does not
// answer is this machine's way to the edge though the relay refused the
// pass, and an edge refusing for the server's registration is that.
func TestDialLinkedLayerAfterARegionalRelayFailure(t *testing.T) {
	relay := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(rw).Encode(edgeproto.ErrorBody{Error: "pass refused: regional pass signature is not from the pinned edge key"})
	}))
	t.Cleanup(relay.Close)
	for _, tc := range []struct {
		name  string
		then  http.HandlerFunc
		layer string
	}{
		{"edge does not answer", func(rw http.ResponseWriter, _ *http.Request) {
			if conn, _, err := rw.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
		}, LayerClientEdge},
		{"edge refuses", func(rw http.ResponseWriter, _ *http.Request) {
			rw.WriteHeader(edgeproto.RefusalNotAttached.Status())
			_ = json.NewEncoder(rw).Encode(edgeproto.ErrorBody{Error: string(edgeproto.RefusalNotAttached)})
		}, LayerRegistration},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newEdgeWorld(t)
			var asked atomic.Int32
			edge := relayFirstEdge(t, relay.URL, &asked, tc.then)
			w.signIn(t, edge.URL)
			_, err := DialLinked(context.Background(), Config{ServerID: w.serverID(), EdgeURL: edge.URL})
			var path *EdgePathError
			if !errors.As(err, &path) || path.Layer != tc.layer || asked.Load() != 1 ||
				!strings.Contains(err.Error(), strings.TrimPrefix(relay.URL, "http://")+" refused: pass refused") {
				t.Fatalf("DialLinked = %v, want layer %s and the relay's refusal", err, tc.layer)
			}
		})
	}
}

func TestEdgeSSHCommandNamesThePathEntry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks needs a privilege on Windows")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	link := filepath.Join(bin, "cloudfield")
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if got, err := EdgeSSHCommand(); err != nil || got != link+" edge-ssh" {
		t.Fatalf("EdgeSSHCommand() = %q, %v; want the PATH entry %s, which survives an upgrade", got, err, link)
	}
	t.Setenv("PATH", t.TempDir())
	if got, err := EdgeSSHCommand(); err != nil || got != exe+" edge-ssh" {
		t.Fatalf("EdgeSSHCommand() = %q, %v; want %s when PATH has no cloudfield", got, err, exe)
	}
}

func TestRunRemoteWiresStdioAndExitStatus(t *testing.T) {
	w := newEdgeWorld(t)
	cfg := Config{Addr: w.listen(t), ServerID: w.serverID()}
	var stdout, stderr bytes.Buffer
	code, err := RunRemote(context.Background(), cfg, "git-upload-pack '/ws.git'",
		strings.NewReader("have abc\n"), &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	if code != 3 {
		t.Fatalf("exit status = %d, want 3", code)
	}
	if want := "ran: git-upload-pack '/ws.git'\nhave abc\n"; stdout.String() != want {
		t.Fatalf("stdout = %q, want %q", stdout.String(), want)
	}
}

func TestParseSSHArgs(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want SSHArgs
	}{
		{[]string{"cloudfield@x.edge.cloudfield.invalid", "git-upload-pack '/w.git'"},
			SSHArgs{User: "cloudfield", Host: "x.edge.cloudfield.invalid", Command: "git-upload-pack '/w.git'"}},
		{[]string{"-o", "SendEnv=GIT_PROTOCOL", "-p", "2222", "git@github.com", "git-receive-pack", "'o/r.git'"},
			SSHArgs{Options: []string{"-o", "SendEnv=GIT_PROTOCOL", "-p", "2222"}, User: "git", Host: "github.com", Command: "git-receive-pack 'o/r.git'"}},
		{[]string{"-4Tp22", "host"}, SSHArgs{Options: []string{"-4Tp22"}, Host: "host"}},
		{[]string{"-G", "host"}, SSHArgs{Options: []string{"-G"}, Host: "host"}},
		{[]string{"--", "-host"}, SSHArgs{Host: "-host"}},
	} {
		got, err := ParseSSHArgs(tc.args)
		if err != nil {
			t.Fatalf("ParseSSHArgs(%q): %v", tc.args, err)
		}
		if fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Errorf("ParseSSHArgs(%q) = %+v, want %+v", tc.args, got, tc.want)
		}
	}
	for _, bad := range [][]string{{"-p"}, {"-Z", "host"}, {"-v"}} {
		if _, err := ParseSSHArgs(bad); err == nil {
			t.Errorf("ParseSSHArgs(%q) succeeded", bad)
		}
	}
}

func TestGitSSHEnvOnlyForEdgeHosts(t *testing.T) {
	id := edgeproto.ServerID(mustSigner(t).PublicKey())
	env, err := GitSSHEnv(GitURL("cloudfield", EdgeHost(id), "ws1"))
	if err != nil {
		t.Fatal(err)
	}
	if len(env) != 1 || !strings.HasPrefix(env[0], "GIT_SSH_COMMAND=") || !strings.HasSuffix(env[0], " edge-ssh") {
		t.Fatalf("GitSSHEnv for an edge host = %q", env)
	}
	for _, u := range []string{GitURL("cloudfield", "host:2222", "ws1"), "git@github.com:o/r.git", "https://example.com/r.git"} {
		if env, err := GitSSHEnv(u); err != nil || env != nil {
			t.Fatalf("GitSSHEnv(%q) = %q, %v; want nothing", u, env, err)
		}
	}
}

func TestNamedEdgeLinkInheritsNoAddressOrServer(t *testing.T) {
	id := edgeproto.ServerID(mustSigner(t).PublicKey())
	cfg := Config{
		Addr: "default:2222", EdgeURL: "https://edge.example", ServerID: "aaaaaaaaaaaaaaaaaaaaaaaaaa",
		Links: []NamedLink{
			{Name: "edge", EdgeURL: "https://edge.example", ServerID: id},
			{Name: "direct", Addr: "direct:2222"},
		},
	}
	edge, _ := cfg.Named("edge")
	if edge.Addr != "" || edge.ServerID != id || edge.GitHost() != EdgeHost(id) {
		t.Fatalf("edge profile = addr %q server %q", edge.Addr, edge.ServerID)
	}
	direct, _ := cfg.Named("direct")
	if direct.ServerID != "" || direct.EdgeURL != "" || direct.GitHost() != "direct:2222" {
		t.Fatalf("direct profile inherited the default link's edge: %+v", direct)
	}
	if got, ok := cfg.ByServerID(id); !ok || got.Active != "edge" {
		t.Fatalf("ByServerID = %+v, %v", got, ok)
	}
}

func TestLoadAcceptsEdgeOnlyLink(t *testing.T) {
	useTempConfigDir(t)
	id := edgeproto.ServerID(mustSigner(t).PublicKey())
	if err := Save(Config{EdgeURL: "https://edge.example", ServerID: id}); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load()
	if err != nil || cfg.ServerID != id {
		t.Fatalf("Load = %+v, %v", cfg, err)
	}
}

func mustSigner(t *testing.T) ssh.Signer {
	t.Helper()
	s, err := ssh.NewSignerFromKey(testhome.Ed25519Key(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// signIn stores the device token for edgeURL, as cloudfield login does.
func (w *edgeWorld) signIn(t *testing.T, edgeURL string) {
	t.Helper()
	dir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{"edges": map[string]any{
		edgeURL: map[string]any{"token": w.token, "signin_origin": edgeURL,
			"account": map[string]any{"provider": edgeproto.ProviderGitHub, "subject": "1001", "login": "octo"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, edgeclient.TokensFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}
