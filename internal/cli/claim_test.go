package cli

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// relay is a fake edge that splices every connect and claim connection
// for the world's device token into serve, and records what reached it:
// each request line and header, every byte the client sent over the
// splice, and every SSH user name an authentication callback saw.
type relay struct {
	*httptest.Server
	mu       sync.Mutex
	requests []string
	wire     bytes.Buffer
	users    []string
}

func (w *edgeWorld) relay(t *testing.T, conf func(*relay) *ssh.ServerConfig) *relay {
	t.Helper()
	r := &relay{}
	splice := func(rw http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.requests = append(r.requests, req.Method+" "+req.URL.String()+" "+strings.Join(headerLines(req.Header), " "))
		r.mu.Unlock()
		if req.Header.Get("Authorization") != "Bearer "+w.token {
			http.Error(rw, "no token", http.StatusUnauthorized)
			return
		}
		ws, err := websocket.Accept(rw, req, nil)
		if err != nil {
			return
		}
		nc := websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
		sc, chans, reqs, err := ssh.NewServerConn(&recordingConn{Conn: nc, r: r}, conf(r))
		if err != nil {
			_ = nc.Close()
			return
		}
		go ssh.DiscardRequests(reqs)
		go func() {
			for nch := range chans {
				_ = nch.Reject(ssh.Prohibited, "test server")
			}
		}()
		_ = sc.Wait()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+edgeproto.PathConnect, splice)
	mux.HandleFunc("GET "+edgeproto.PathClaimConnect, splice)
	r.Server = httptest.NewServer(mux)
	t.Cleanup(r.Close)
	return r
}

func headerLines(h http.Header) []string {
	var out []string
	for k, vs := range h {
		out = append(out, k+": "+strings.Join(vs, ","))
	}
	return out
}

// recordingConn copies what the client sends into its relay's record.
type recordingConn struct {
	net.Conn
	r *relay
}

func (c *recordingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.r.mu.Lock()
	c.r.wire.Write(p[:n])
	c.r.mu.Unlock()
	return n, err
}

// serverConfig admits the world's device key under any user name, and
// records every user name an authentication attempt carried.
func (w *edgeWorld) serverConfig(host ssh.Signer) func(*relay) *ssh.ServerConfig {
	return func(r *relay) *ssh.ServerConfig {
		conf := &ssh.ServerConfig{
			PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
				r.mu.Lock()
				r.users = append(r.users, meta.User())
				r.mu.Unlock()
				if bytes.Equal(key.Marshal(), w.device.Marshal()) {
					return nil, nil
				}
				return nil, errors.New("unknown key")
			},
		}
		conf.AddHostKey(host)
		return conf
	}
}

func claimCode(t *testing.T, serverID string) (code, secret string) {
	t.Helper()
	code, err := edgeproto.NewClaimCode(serverID)
	if err != nil {
		t.Fatal(err)
	}
	return code, strings.TrimPrefix(code, serverID+"-")
}

func TestClaimOffersTheCodeOnlyToTheServerItNames(t *testing.T) {
	w := newEdgeWorld(t)
	impostor := mustSigner(t)
	r := w.relay(t, w.serverConfig(impostor))
	w.signIn(t, r.URL)
	code, secret := claimCode(t, w.serverID())

	_, err := DialClaim(context.Background(), Config{EdgeURL: r.URL}, code)
	if err == nil {
		t.Fatal("DialClaim accepted a server whose host key does not derive the id in the code")
	}
	for _, want := range []string{ssh.FingerprintSHA256(impostor.PublicKey()), edgeproto.ServerID(impostor.PublicKey()), w.serverID()} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("error %q shows the claim secret", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.users) != 0 {
		t.Fatalf("the impostor saw authentication as %q", r.users)
	}
	if bytes.Contains(r.wire.Bytes(), []byte(secret)) {
		t.Fatal("the claim secret crossed the relay")
	}
	for _, req := range r.requests {
		if strings.Contains(req, secret) {
			t.Fatalf("the edge request %q carries the claim secret", req)
		}
		if !strings.Contains(req, edgeproto.ClaimConnectPath(w.serverID())) {
			t.Fatalf("the claim went to %q, not the claim path", req)
		}
	}
}

func TestClaimPresentsTheCodeAsTheSSHUser(t *testing.T) {
	w := newEdgeWorld(t)
	r := w.relay(t, w.serverConfig(w.host))
	w.signIn(t, r.URL)
	code, secret := claimCode(t, w.serverID())

	conn, err := DialClaim(context.Background(), Config{EdgeURL: r.URL, Addr: closedAddr(t)}, " "+strings.ToUpper(code)+"\n")
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if conn.cfg.ServerID != w.serverID() {
		t.Fatalf("claim connection config names server %q, want %q", conn.cfg.ServerID, w.serverID())
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if want := "claim:" + code + ":github:1001"; len(r.users) == 0 || r.users[0] != want {
		t.Fatalf("the server saw users %q, want %q", r.users, want)
	}
	// Encrypted by then: the code is in the user name and nowhere else.
	if bytes.Contains(r.wire.Bytes(), []byte(secret)) {
		t.Fatal("the claim secret crossed the relay in the clear")
	}
}

const claimAdvice = "The claim was not confirmed. Claim again with the same code; " +
	"if the claim code is refused, get a new one with sudo cloudfield-server edge claim-code."

type tcpConnKey struct{}

// claimEdge is a fake edge whose claim connections run the SSH handshake
// with auth as the server's answer to the claim. auth gets the
// connection's websocket and its TCP connection.
func claimEdge(t *testing.T, w *edgeWorld, auth func(*websocket.Conn, *net.TCPConn) (*ssh.Permissions, error)) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+edgeproto.PathClaimConnect, func(rw http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer "+w.token {
			http.Error(rw, "no token", http.StatusUnauthorized)
			return
		}
		ws, err := websocket.Accept(rw, req, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.CloseNow() }()
		tcp := req.Context().Value(tcpConnKey{}).(*net.TCPConn)
		conf := &ssh.ServerConfig{PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
			return auth(ws, tcp)
		}}
		conf.AddHostKey(w.host)
		_, _, _, _ = ssh.NewServerConn(websocket.NetConn(context.Background(), ws, websocket.MessageBinary), conf)
	})
	edge := httptest.NewUnstartedServer(mux)
	edge.Config.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		return context.WithValue(ctx, tcpConnKey{}, c)
	}
	edge.Start()
	t.Cleanup(edge.Close)
	w.signIn(t, edge.URL)
	return edge.URL
}

// A claim whose connection ends while the server holds the claim code,
// dropped, reset, or closed with RefusalNotConnected as an edge does at
// shutdown, fails with the connection error as it was, then one line on
// what to do. A refusal from the server is its own answer and gets none.
func TestClaimCutOffSaysItWasNotConfirmed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		auth  func(*websocket.Conn, *net.TCPConn) (*ssh.Permissions, error)
		cause string
	}{
		{"dropped", func(ws *websocket.Conn, _ *net.TCPConn) (*ssh.Permissions, error) {
			_ = ws.CloseNow()
			return nil, errors.New("dropped")
		}, "EOF"},
		{"reset", func(_ *websocket.Conn, tcp *net.TCPConn) (*ssh.Permissions, error) {
			_ = tcp.SetLinger(0)
			_ = tcp.Close()
			return nil, errors.New("reset")
		}, "a connection reset"},
		{"closed at shutdown", func(ws *websocket.Conn, _ *net.TCPConn) (*ssh.Permissions, error) {
			_ = ws.Close(websocket.StatusPolicyViolation, string(edgeproto.RefusalNotConnected))
			return nil, errors.New("the edge stopped")
		}, `received close frame: status = StatusPolicyViolation and reason = "` + string(edgeproto.RefusalNotConnected) + `"`},
		{"refused by the server", func(*websocket.Conn, *net.TCPConn) (*ssh.Permissions, error) {
			return nil, &ssh.BannerError{Err: edgeproto.RefusalClaimWrong, Message: edgeproto.RefusedBy(edgeproto.RefusalClaimWrong).Banner()}
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newEdgeWorld(t)
			edge := claimEdge(t, w, tc.auth)
			code, _ := claimCode(t, w.serverID())

			_, err := DialClaim(context.Background(), Config{EdgeURL: edge}, code)
			if tc.cause == "" {
				var refused *edgeproto.Refused
				if !errors.As(err, &refused) || refused.Kind != edgeproto.RefusedClaimWrong || strings.Contains(err.Error(), claimAdvice) {
					t.Fatalf("claim the server refused: %v, want its refusal alone", err)
				}
				return
			}
			if err == nil {
				t.Fatal("a claim whose connection was cut off succeeded")
			}
			cause, ok := strings.CutSuffix(err.Error(), "\n"+claimAdvice)
			if !ok || !strings.HasPrefix(cause, "ssh handshake with "+EdgeHost(w.serverID())+": ssh: handshake failed: ") ||
				(tc.name != "reset" || !connReset(err)) && !strings.HasSuffix(cause, tc.cause) || strings.Contains(cause, "\n") {
				t.Fatalf("claim cut off: %q, want the connection error ending in %q, then %q", err, tc.cause, claimAdvice)
			}
		})
	}
}

// A claim the server holds past the client's own handshake limit gets the
// same line; one the caller cancels does not.
func TestClaimPastTheDeadlineSaysItWasNotConfirmed(t *testing.T) {
	prev := handshakeTimeout
	handshakeTimeout = 300 * time.Millisecond
	t.Cleanup(func() { handshakeTimeout = prev })
	w := newEdgeWorld(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	edge := claimEdge(t, w, func(*websocket.Conn, *net.TCPConn) (*ssh.Permissions, error) {
		<-release
		return nil, errors.New("released")
	})
	code, _ := claimCode(t, w.serverID())

	_, err := DialClaim(context.Background(), Config{EdgeURL: edge}, code)
	if err == nil || !strings.HasSuffix(err.Error(), "\n"+claimAdvice) {
		t.Fatalf("claim past the handshake deadline: %v, want it to end with %q", err, claimAdvice)
	}

	handshakeTimeout = time.Minute
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err = DialClaim(ctx, Config{EdgeURL: edge}, code); err == nil || strings.Contains(err.Error(), claimAdvice) {
		t.Fatalf("claim the caller cancelled: %v, want no %q", err, claimAdvice)
	}
}

func TestHostKeyFingerprintStopsBeforeAuthentication(t *testing.T) {
	w := newEdgeWorld(t)
	r := w.relay(t, w.serverConfig(w.host))
	w.signIn(t, r.URL)
	got, err := HostKeyFingerprint(context.Background(), r.URL, w.serverID())
	if err != nil {
		t.Fatal(err)
	}
	if want := ssh.FingerprintSHA256(w.host.PublicKey()); got != want {
		t.Fatalf("fingerprint = %s, want %s", got, want)
	}
	other := edgeproto.ServerID(mustSigner(t).PublicKey())
	if _, err := HostKeyFingerprint(context.Background(), r.URL, other); err == nil || !strings.Contains(err.Error(), "not the listed server "+other) {
		t.Fatalf("HostKeyFingerprint for another id = %v, want the key refused", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.users) != 0 {
		t.Fatalf("reading the host key authenticated as %q", r.users)
	}
}

// edgeRefusal is DialLinked's error through a relay to a server that
// refuses every key with banner.
func edgeRefusal(t *testing.T, banner string) error {
	t.Helper()
	w := newEdgeWorld(t)
	r := w.relay(t, func(*relay) *ssh.ServerConfig {
		conf := &ssh.ServerConfig{
			PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
				return nil, &ssh.BannerError{Err: errors.New("pending"), Message: banner}
			},
		}
		conf.AddHostKey(w.host)
		return conf
	})
	w.signIn(t, r.URL)
	_, err := DialLinked(context.Background(), Config{EdgeURL: r.URL, ServerID: w.serverID()})
	if err == nil {
		t.Fatal("DialLinked succeeded for a pending device")
	}
	return err
}

// A device the server does not admit yet fails with the server's
// refusal itself, whose text is the prose with the commands that fix it
// and nothing of the failed handshake. Git and the sync daemon dial
// through DialLinked too.
func TestEdgeRefusalCarriesTheServersMessage(t *testing.T) {
	want := &edgeproto.Refused{Kind: edgeproto.RefusedDevicePending, Device: "laptop",
		Account: "github account octo", ApprovalCode: "ABCD-EFGH"}
	err := edgeRefusal(t, want.Banner())
	var refused *edgeproto.Refused
	if !errors.As(err, &refused) || *refused != *want {
		t.Fatalf("DialLinked = %#v, want the server's refusal %#v", err, want)
	}
	if msg := err.Error(); msg != want.Error() || !strings.Contains(msg, "\n  sudo cloudfield-server device approve ABCD-EFGH") {
		t.Fatalf("error %q, want the refusal's prose %q alone", msg, want.Error())
	}
}

// A server older than joining by signing in refuses an invited account
// that links it by id; the refusal names the invitation's link.
func TestEdgeRefusalOfAnOlderServerNamesTheInvitationLink(t *testing.T) {
	err := edgeRefusal(t, (&edgeproto.Refused{Kind: edgeproto.RefusedInvitationNeedsLink, Account: "github account dana"}).Banner())
	if want := "github account dana is invited to this server; open the invitation link the admin sent, or run: cloudfield link <link>"; err.Error() != want {
		t.Fatalf("error %q, want %q", err, want)
	}
}

// An older server's prose banner is shown line by line, with control
// characters replaced.
func TestEdgeRefusalOfAnOlderServerKeepsItsBanner(t *testing.T) {
	err := edgeRefusal(t, "device \"laptop\" is waiting for approval. From a device this account already uses, or as an admin, run:\n"+
		"  cloudfield device approve ABCD-EFGH\nor on the server:\n  sudo cloudfield-server device approve ABCD-EFGH\x1b[2J\n")
	msg := err.Error()
	for _, want := range []string{
		"server said:",
		"\n      cloudfield device approve ABCD-EFGH\n",
		"\n      sudo cloudfield-server device approve ABCD-EFGH?[2J",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q lacks %q", msg, want)
		}
	}
	if strings.ContainsRune(msg, '\x1b') {
		t.Errorf("error %q passes an escape character through", msg)
	}
}
