package edgetest

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/edge/relay"
)

// proxy stands between the edge and everything that dials it. It passes
// every request through unchanged but for the X-Forwarded-For a reverse
// proxy sets, and additionally decodes the control channels it carries,
// recording each message. A test makes it act as a
// compromised edge: it injects messages in either direction, alters or
// drops them in flight, routes a client's connection to another server,
// and answers the data sockets of opens it forged itself.
// On a connection whose Hello asks the edge to sign, every message from
// the edge must be its next one signed with the edge's key, read from
// keyFile, verified as the server does before any test sees it; anything
// else ends the connection and fails the test. The proxy signs again what
// it passes or injects to the server, so dropped, altered and injected
// messages keep the numbering the server checks. The same holds the other
// way: a server's signed message must verify as its next one, for the
// challenge, hello and ready the server saw, an unsigned one after it
// fails the test, and the proxy signs what it
// passes or adds to the edge again with the server's host key, given
// to addServerKey, for those the edge saw.
type proxy struct {
	keyFile string
	// serverKeys are the host keys of the servers the harness runs, by
	// server id.
	serverKeys map[string]ssh.Signer
	mu         sync.Mutex
	// fault is the first message from the edge, or a signing server, that
	// was not its next signed one.
	fault   error
	blocked bool
	links   []*controlLink
	log     []logEntry
	changed chan struct{}
	// tamper, when set, sees each control message before it is passed on
	// and returns the message to pass on instead, or false to drop it.
	tamper func(logEntry) (edgeproto.Message, bool)
	// plainToEdge has the edge receive every server message plain.
	plainToEdge bool
	// route, when set, rewrites the path of every other request.
	route func(path string) string
	// infoDelay holds back every answer to edgeproto.PathEdgeInfo: a
	// longer path to the edge.
	infoDelay time.Duration
	// forged holds the data sockets of forged opens, by connection id,
	// until the server dials them.
	forged map[string]chan net.Conn
}

type controlLink struct {
	serverID string
	// host is the host the agent dialed, which picks the relay origin.
	host        string
	agent, edge *websocket.Conn
	// closing is set once a pump passes a close on. websocket.Conn.Close
	// reads the rest of the connection for the peer's close while the
	// other pump may be reading it, and that pump's Read can then return
	// part of a message with no error, so it drops a message that is not
	// whole JSON and checks, but does not pass on, one that is.
	closing atomic.Bool
	// toServer holds the one write to the server in progress and what the
	// edge signs this connection's messages for: the origin of its
	// Challenge and the nonce and protocol of the Hello the edge got,
	// which set signs. fromEdge numbers the messages the edge sent, seq
	// those the proxy sent the server.
	toServer sync.Mutex
	origin   string
	nonce    []byte
	protocol int
	signs    bool
	key      ed25519.PrivateKey
	fromEdge uint64
	seq      uint64
	// The server's side, also held by toServer: the challenge, hello and
	// ready as the server saw them and as the edge did, the challenge
	// nonce and protocol the server signs for, whether the edge's ready
	// asked, the server's host key and, when the harness runs the server,
	// its signer. fromServer numbers the server's signed messages, toEdge
	// those the proxy signed for the edge.
	serverChallenge, serverHello, serverReady []byte
	edgeChallenge, edgeHello, edgeReady       []byte
	serverNonce, edgeNonce                    []byte
	serverProtocol                            int
	asked, serverSigns                        bool
	hostKey                                   ssh.PublicKey
	serverKey                                 ssh.Signer
	fromServer, toEdge                        uint64
}

type logEntry struct {
	link     *controlLink
	serverID string
	fromEdge bool
	msg      edgeproto.Message
}

func newProxy(t *testing.T, keyFile string) *proxy {
	p := &proxy{keyFile: keyFile, serverKeys: map[string]ssh.Signer{}, changed: make(chan struct{}), forged: map[string]chan net.Conn{}}
	t.Cleanup(func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.fault != nil {
			t.Error(p.fault)
		}
	})
	return p
}

func (p *proxy) handler(backAddr string) http.Handler {
	target := &url.URL{Scheme: "http", Host: backAddr}
	rp := &httputil.ReverseProxy{
		// The edge picks the origin by host name, so the request keeps
		// the one the client named.
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = r.In.Host
			r.SetXForwarded()
		},
		ErrorLog: log.New(io.Discard, "", 0),
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == edgeproto.PathServerControl {
			p.serveControl(w, r, backAddr)
			return
		}
		if id, ok := strings.CutPrefix(r.URL.Path, "/v1/server/data/"); ok && p.serveForged(w, r, id) {
			return
		}
		p.mu.Lock()
		route, delay := p.route, p.infoDelay
		p.mu.Unlock()
		if route != nil {
			r.URL.Path = route(r.URL.Path)
		}
		if r.URL.Path == edgeproto.PathEdgeInfo {
			time.Sleep(delay)
		}
		// The transport may still be reading the request body when the
		// edge's answer arrives; a server that is not full duplex closes
		// the body once the answer starts, which fails that read and
		// drops the connection mid-answer.
		if err := http.NewResponseController(w).EnableFullDuplex(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		rp.ServeHTTP(w, r)
	})
}

func (p *proxy) serveControl(w http.ResponseWriter, r *http.Request, backAddr string) {
	p.mu.Lock()
	blocked := p.blocked
	p.mu.Unlock()
	if blocked {
		http.Error(w, "control channels blocked by the test", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The edge picks the origin by host name, so the dial keeps the one
	// the server named.
	peer, _, _ := net.SplitHostPort(r.RemoteAddr)
	edgeWS, refused, err := websocket.Dial(ctx, "ws://"+backAddr+edgeproto.PathServerControl,
		&websocket.DialOptions{CompressionMode: websocket.CompressionDisabled, Host: r.Host,
			HTTPHeader: http.Header{relay.HeaderForwardedFor: {peer}}})
	if err != nil && refused != nil && refused.StatusCode != http.StatusSwitchingProtocols {
		maps.Copy(w.Header(), refused.Header)
		w.WriteHeader(refused.StatusCode)
		_, _ = io.Copy(w, refused.Body)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	agentWS, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		_ = edgeWS.CloseNow()
		return
	}
	for _, c := range []*websocket.Conn{edgeWS, agentWS} {
		c.SetReadLimit(edgeproto.MaxControlMessageSize)
	}
	l := &controlLink{host: r.Host, agent: agentWS, edge: edgeWS}
	p.mu.Lock()
	p.links = append(p.links, l)
	p.mu.Unlock()
	done := make(chan struct{}, 2)
	go func() { p.pump(ctx, l, edgeWS, agentWS, true); done <- struct{}{} }()
	go func() { p.pump(ctx, l, agentWS, edgeWS, false); done <- struct{}{} }()
	<-done
	_ = agentWS.CloseNow()
	_ = edgeWS.CloseNow()
}

// pump copies one direction of a control channel, recording each message
// and passing the close reason on.
func (p *proxy) pump(ctx context.Context, l *controlLink, src, dst *websocket.Conn, fromEdge bool) {
	for {
		typ, data, err := src.Read(ctx)
		if err != nil {
			var ce websocket.CloseError
			if errors.As(err, &ce) {
				l.closing.Store(true)
				_ = dst.Close(ce.Code, ce.Reason)
			}
			return
		}
		closing := l.closing.Load()
		if closing && !json.Valid(data) {
			continue
		}
		raw := data
		if fromEdge {
			data, err = p.verifyFromEdge(l, data)
		} else {
			data, err = p.verifyFromServer(l, data)
		}
		if err != nil {
			p.mu.Lock()
			if p.fault == nil {
				p.fault = err
			}
			p.mu.Unlock()
			return
		}
		if closing {
			continue
		}
		changed := false
		var ready bool
		if m, decodeErr := edgeproto.DecodeControl(data); decodeErr == nil {
			e := p.record(l, fromEdge, m)
			p.mu.Lock()
			tamper := p.tamper
			p.mu.Unlock()
			out := m
			if tamper != nil {
				var keep bool
				if out, keep = tamper(e); !keep {
					continue
				}
				if data, err = edgeproto.EncodeControl(out); err != nil {
					return
				}
				changed = true
			}
			l.toServer.Lock()
			if ch, ok := m.(edgeproto.Challenge); ok && fromEdge {
				l.origin, l.edgeChallenge, l.edgeNonce = ch.Origin, raw, ch.Nonce
				l.serverChallenge, l.serverNonce = data, out.(edgeproto.Challenge).Nonce
			}
			if hello, ok := out.(edgeproto.Hello); ok && !fromEdge {
				l.nonce, l.protocol = hello.NoticeNonce, min(hello.Version, edgeproto.Version)
				l.signs = hello.SignFrames && len(hello.NoticeNonce) == edgeproto.NonceSize
				l.serverHello, l.edgeHello, l.serverProtocol = raw, data, m.(edgeproto.Hello).Version
				if key, kerr := m.(edgeproto.Hello).PublicKey(); kerr == nil {
					l.hostKey = key
					p.mu.Lock()
					l.serverKey = p.serverKeys[edgeproto.ServerID(key)]
					p.mu.Unlock()
				}
			}
			if r, ok := m.(edgeproto.Ready); ok && fromEdge {
				l.edgeReady, l.asked, ready = raw, r.SignFrames, true
			}
			l.toServer.Unlock()
		}
		if fromEdge {
			err = p.writeToServer(ctx, l, typ, data, ready)
		} else {
			err = p.writeToEdge(ctx, l, typ, data, raw, changed)
		}
		// A pump that returned on a closed dst would let serveControl's
		// CloseNow cut off the close frame the other pump is passing on.
		if err != nil && !errors.Is(err, net.ErrClosed) {
			return
		}
	}
}

// addServerKey lets the proxy sign as the server holding key, for the
// messages it passes or adds to the edge.
func (p *proxy) addServerKey(key ssh.Signer) {
	p.mu.Lock()
	p.serverKeys[edgeproto.ServerID(key.PublicKey())] = key
	p.mu.Unlock()
}

// verifyFromServer returns the message data the server sent on l. A
// signed one must verify as the server's next signed message, and
// verifyFromServer returns the frame inside; once one has, an unsigned
// one is a fault.
func (p *proxy) verifyFromServer(l *controlLink, data []byte) ([]byte, error) {
	l.toServer.Lock()
	defer l.toServer.Unlock()
	if !edgeproto.IsSignedFrame(data) {
		if l.serverSigns {
			return nil, fmt.Errorf("the server's message after %d signed ones to the edge came unsigned", l.fromServer)
		}
		return data, nil
	}
	if l.hostKey == nil {
		return nil, errors.New("a signed message from a server before its hello")
	}
	frame, err := edgeproto.VerifyServerFrame(l.hostKey, l.origin, l.serverNonce,
		edgeproto.ServerFrameTranscript(l.serverChallenge, l.serverHello, l.serverReady), l.serverProtocol, l.fromServer, data)
	if err != nil {
		return nil, fmt.Errorf("the server's message %d to the edge: %w", l.fromServer, err)
	}
	l.fromServer++
	l.serverSigns = true
	return frame, nil
}

// writeToEdge writes frame to l's edge. Once l's server signs, it signs
// frame as the server's next message for what the edge saw; without the
// server's key it passes raw, the message as the server sent it, which
// changed must not be.
func (p *proxy) writeToEdge(ctx context.Context, l *controlLink, typ websocket.MessageType, frame, raw []byte, changed bool) error {
	l.toServer.Lock()
	defer l.toServer.Unlock()
	p.mu.Lock()
	signs := l.serverSigns && l.asked && !p.plainToEdge
	p.mu.Unlock()
	switch {
	case signs && l.serverKey != nil:
		env, err := edgeproto.SignServerFrame(l.serverKey, l.origin, l.edgeNonce,
			edgeproto.ServerFrameTranscript(l.edgeChallenge, l.edgeHello, l.edgeReady), l.protocol, l.toEdge, frame)
		if err != nil {
			return err
		}
		typ, frame = websocket.MessageText, env
	case signs && (changed || raw == nil):
		return errors.New("the proxy holds no key to sign a changed message as the server")
	case signs:
		frame = raw
	}
	if err := l.edge.Write(ctx, typ, frame); err != nil {
		return err
	}
	if signs {
		l.toEdge++
	}
	return nil
}

// verifyFromEdge returns the message data the edge sent on l. When l's
// Hello asked the edge to sign, data must verify as the edge's next
// signed message, and verifyFromEdge returns the frame inside.
func (p *proxy) verifyFromEdge(l *controlLink, data []byte) ([]byte, error) {
	l.toServer.Lock()
	defer l.toServer.Unlock()
	if !l.signs {
		return data, nil
	}
	serverID, err := p.signer(l)
	if err != nil {
		return nil, err
	}
	if !edgeproto.IsSignedFrame(data) {
		var typed struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(data, &typed)
		return nil, fmt.Errorf("the edge sent message %d to server %s unsigned, of type %q", l.fromEdge, serverID, typed.Type)
	}
	frame, err := edgeproto.VerifyFrame(l.key.Public().(ed25519.PublicKey), serverID, l.origin, l.nonce, l.protocol, l.fromEdge, data)
	if err != nil {
		return nil, fmt.Errorf("the edge's message %d to server %s: %w", l.fromEdge, serverID, err)
	}
	l.fromEdge++
	return frame, nil
}

// writeToServer writes frame to l's server. When l's Hello asked the edge
// to sign, it signs frame as the edge's next message. A ready's bytes, as
// written, are the server's for its transcript.
func (p *proxy) writeToServer(ctx context.Context, l *controlLink, typ websocket.MessageType, frame []byte, ready bool) error {
	l.toServer.Lock()
	defer l.toServer.Unlock()
	if l.signs {
		serverID, err := p.signer(l)
		if err != nil {
			return err
		}
		env, err := edgeproto.SignFrame(l.key, serverID, l.origin, l.nonce, l.protocol, l.seq, frame)
		if err != nil {
			return err
		}
		typ, frame = websocket.MessageText, env
	}
	if ready {
		l.serverReady = frame
	}
	if err := l.agent.Write(ctx, typ, frame); err != nil {
		return err
	}
	if l.signs {
		l.seq++
	}
	return nil
}

// signer loads the edge's key into l, held by l.toServer, and returns
// the server id the edge signs l's messages for.
func (p *proxy) signer(l *controlLink) (string, error) {
	if l.key == nil {
		key, err := readEdgeKey(p.keyFile)
		if err != nil {
			return "", err
		}
		l.key = key
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return l.serverID, nil
}

func (p *proxy) record(l *controlLink, fromEdge bool, m edgeproto.Message) logEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch m := m.(type) {
	case edgeproto.Hello:
		if key, err := m.PublicKey(); err == nil {
			l.serverID = edgeproto.ServerID(key)
		}
	case edgeproto.Ready:
		l.serverID = m.ServerID
	}
	e := logEntry{link: l, serverID: l.serverID, fromEdge: fromEdge, msg: m}
	p.log = append(p.log, e)
	close(p.changed)
	p.changed = make(chan struct{})
	return e
}

// setTamper installs f as the proxy's tamper function until the test
// ends, or clears it with nil.
func (p *proxy) setTamper(t *testing.T, f func(logEntry) (edgeproto.Message, bool)) {
	p.mu.Lock()
	p.tamper = f
	p.mu.Unlock()
	t.Cleanup(func() {
		p.mu.Lock()
		p.tamper = nil
		p.mu.Unlock()
	})
}

// setPlainToEdge sets plainToEdge until the test ends.
func (p *proxy) setPlainToEdge(t *testing.T, plain bool) {
	p.mu.Lock()
	p.plainToEdge = plain
	p.mu.Unlock()
	t.Cleanup(func() {
		p.mu.Lock()
		p.plainToEdge = false
		p.mu.Unlock()
	})
}

func (p *proxy) setRoute(t *testing.T, f func(string) string) {
	p.mu.Lock()
	p.route = f
	p.mu.Unlock()
	t.Cleanup(func() {
		p.mu.Lock()
		p.route = nil
		p.mu.Unlock()
	})
}

// mark is where the log ends now; await with it sees only later messages.
func (p *proxy) mark() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.log)
}

// await returns the first message recorded at or after from that match
// accepts, waiting for it when there is none yet.
func (p *proxy) await(t *testing.T, what string, from int, match func(logEntry) bool) logEntry {
	t.Helper()
	timeout := time.After(waitTimeout)
	for {
		p.mu.Lock()
		for _, e := range p.log[from:] {
			if match(e) {
				p.mu.Unlock()
				return e
			}
		}
		changed := p.changed
		p.mu.Unlock()
		select {
		case <-changed:
		case <-timeout:
			t.Fatalf("no %s within %s", what, waitTimeout)
		}
	}
}

// inject sends m on the newest control channel of serverID, to the server
// when toServer is set and to the edge otherwise.
func (p *proxy) inject(t *testing.T, serverID string, m edgeproto.Message, toServer bool) {
	t.Helper()
	data, err := edgeproto.EncodeControl(m)
	if err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	var l *controlLink
	for _, c := range p.links {
		if c.serverID == serverID {
			l = c
		}
	}
	p.mu.Unlock()
	if l == nil {
		t.Fatalf("no control channel of server %s", serverID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	if toServer {
		err = p.writeToServer(ctx, l, websocket.MessageText, data, false)
	} else {
		err = p.writeToEdge(ctx, l, websocket.MessageText, data, nil, true)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// serveForged answers the data socket of a forged open, reporting whether
// connID was one.
func (p *proxy) serveForged(w http.ResponseWriter, r *http.Request, connID string) bool {
	p.mu.Lock()
	ch, ok := p.forged[connID]
	delete(p.forged, connID)
	p.mu.Unlock()
	if !ok {
		return false
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return true
	}
	ctx, cancel := context.WithCancel(context.Background())
	nc := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	ch <- closeConn{Conn: nc, cancel: cancel}
	<-ctx.Done()
	return true
}

// closeConn ends the forged data socket's handler when closed.
type closeConn struct {
	net.Conn
	cancel context.CancelFunc
}

func (c closeConn) Close() error {
	err := c.Conn.Close()
	c.cancel()
	return err
}

// cutServers disconnects every server from the edge and keeps them off it
// until restoreServers, while clients still reach the edge.
func (p *proxy) cutServers() {
	p.mu.Lock()
	p.blocked = true
	p.mu.Unlock()
	p.closeLinks()
}

func (p *proxy) restoreServers() {
	p.mu.Lock()
	p.blocked = false
	p.mu.Unlock()
}

func (p *proxy) closeLinks() {
	p.mu.Lock()
	links := p.links
	p.links = nil
	p.mu.Unlock()
	for _, l := range links {
		_ = l.agent.CloseNow()
		_ = l.edge.CloseNow()
	}
}

// forgery is what an attacker holding the edge's signing key sends a
// server: a grant it signs itself, for any account and device key.
type forgery struct {
	kind    string
	account edgeproto.Account
	key     ssh.PublicKey
}

// forge signs f's grant for server s with the edge's real key, sends the
// open on s's control channel as the edge would, and returns the server's
// refusal of the open, or the data socket the server attached for it.
func (h *harness) forge(t *testing.T, s *serverNode, f forgery) (net.Conn, error) {
	t.Helper()
	connID := edgeproto.NewConnID()
	now := time.Now()
	grant, err := edgeproto.SignGrant(h.edgeKey(), edgeproto.Grant{
		Issuer: h.relayURL, ServerID: s.id, ConnID: connID, Kind: f.kind, Account: f.account,
		DeviceID: "forged-" + connID, DeviceKey: edgeproto.DeviceKeyLine(f.key), DeviceLabel: "attacker laptop",
		IssuedAt: now, ExpiresAt: now.Add(edgeproto.GrantTTL),
	})
	if err != nil {
		t.Fatal(err)
	}
	return h.sendOpen(t, s, edgeproto.Open{ConnID: connID, Ticket: edgeproto.NewToken(), Kind: f.kind, Grant: grant})
}

// sendOpen sends open to s as the edge and returns the data socket the
// server attaches, or its refusal.
func (h *harness) sendOpen(t *testing.T, s *serverNode, open edgeproto.Open) (net.Conn, error) {
	t.Helper()
	attached := make(chan net.Conn, 1)
	h.proxy.mu.Lock()
	h.proxy.forged[open.ConnID] = attached
	h.proxy.mu.Unlock()
	from := h.proxy.mark()
	h.proxy.inject(t, s.id, open, true)
	res := h.proxy.await(t, "the server's answer to "+open.ConnID, from, func(e logEntry) bool {
		r, ok := e.msg.(edgeproto.OpenResult)
		return ok && !e.fromEdge && r.ConnID == open.ConnID
	}).msg.(edgeproto.OpenResult)
	if res.Error != "" {
		return nil, errors.New(res.Error)
	}
	select {
	case nc := <-attached:
		t.Cleanup(func() { _ = nc.Close() })
		return nc, nil
	case <-time.After(waitTimeout):
		t.Fatalf("server did not attach the data socket of %s", open.ConnID)
		return nil, nil
	}
}

// sshOver runs an SSH handshake with s over nc as user with signer,
// pinning s's host key, and returns the client or the handshake error
// with every banner the server sent.
func sshOver(nc net.Conn, s *serverNode, user string, signer ssh.Signer) (*ssh.Client, string, error) {
	var banner strings.Builder
	_ = nc.SetDeadline(time.Now().Add(waitTimeout))
	cc, chans, reqs, err := ssh.NewClientConn(nc, "edge", &ssh.ClientConfig{
		User: user,
		Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if !edgeproto.HostKeyMatches(key, s.id) {
				return errors.New("host key is not server " + s.id)
			}
			return nil
		},
		BannerCallback: func(m string) error { banner.WriteString(m); return nil },
	})
	if err != nil {
		_ = nc.Close()
		return nil, banner.String(), err
	}
	_ = nc.SetDeadline(time.Time{})
	return ssh.NewClient(cc, chans, reqs), banner.String(), nil
}
