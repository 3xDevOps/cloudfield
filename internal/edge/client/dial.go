package edgeclient

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// connectTimeout bounds the relayed connection's opening: the edge answers
// once the server has attached, which it may take AttachDeadline to do.
const connectTimeout = edgeproto.AttachDeadline + 20*time.Second

const (
	relayStageTimeout = 3 * time.Second
	// regionalRetry is how long after a regional relay failed this
	// machine asks its edge for none.
	regionalRetry = 10 * time.Minute
)

// relayLimit bounds a regional relay's part of a connection, up to the
// server's first byte: the relay holds the client up to AttachDeadline
// for the server's side. Tests shorten it.
var relayLimit = edgeproto.AttachDeadline + 2*time.Second

// Dial opens a relayed connection to serverID through the edge, as the
// signed-in account on this device. The result carries the SSH stream end
// to end; the caller verifies the server's host key against serverID.
// ctx bounds only the opening; the connection lives until it is closed.
//
// Dial asks the edge for a regional relay unless one failed this machine
// within regionalRetry. When the edge names one, Dial connects there with
// the pass the edge sent, never the device token. When that fails, Dial
// records the time, connects through the edge once more without asking,
// and returns the relay's failure as the result's Fallback.
func (c *Client) Dial(ctx context.Context, serverID string) (*Conn, error) {
	return c.dial(ctx, "connect to server "+serverID, serverID, edgeproto.ConnectPath(serverID), true)
}

// DialClaim opens a relayed claim connection to serverID, which the edge
// admits only while the server has no owner. The claim code travels in
// the SSH user name of that connection, inside SSH, so the caller must
// verify the host key against serverID before it authenticates.
func (c *Client) DialClaim(ctx context.Context, serverID string) (*Conn, error) {
	return c.dial(ctx, "claim server "+serverID, serverID, edgeproto.ClaimConnectPath(serverID), false)
}

func (c *Client) dial(ctx context.Context, op, serverID, path string, regional bool) (*Conn, error) {
	if !edgeproto.ValidServerID(serverID) {
		return nil, fmt.Errorf("%s: %q is not a server id", op, serverID)
	}
	s, err := c.session()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	// A failure time ahead of the clock predates a clock correction.
	if d := time.Since(s.RegionalFailed); d >= 0 && d < regionalRetry {
		regional = false
	}
	nc, r, err := c.connect(ctx, op, path, s.Token, regional)
	if r == nil {
		return nc, err
	}
	nc, relayErr := c.follow(ctx, op, *r)
	if relayErr == nil {
		return nc, nil
	}
	if ctx.Err() != nil {
		// As text, so that no relay's refusal passes for the edge's.
		return nil, fmt.Errorf("%v: %w", relayErr, ctx.Err())
	}
	if werr := updateTokens(c.dir, func(f tokensFile) {
		if e, ok := f.Edges[c.origin]; ok {
			e.RegionalFailed = time.Now()
			f.Edges[c.origin] = e
		}
	}); werr != nil {
		relayErr = fmt.Errorf("%w (not recorded, so the next connection tries the relay again: %v)", relayErr, werr)
	}
	nc, _, err = c.connect(ctx, op, path, s.Token, false)
	if err != nil {
		return nil, fmt.Errorf("%v, then %w", relayErr, err)
	}
	nc.Fallback = relayErr
	return nc, nil
}

// connect opens path on the edge with token. When regional it asks for a
// regional relay, and an answer that names one is a route instead of a
// connection.
func (c *Client) connect(ctx context.Context, op, path, token string, regional bool) (*Conn, *route, error) {
	var via carrier
	transport := newTransport(stageTimeout, via.dialed)
	defer transport.CloseIdleConnections()
	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	header.Set(edgeproto.HeaderVersion, strconv.Itoa(edgeproto.Version))
	if regional {
		header.Set(edgeproto.HeaderRegionalRelay, edgeproto.RegionalRelayAccept)
	}
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, c.origin+path, &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: transport, CheckRedirect: noRedirect},
		HTTPHeader: header,
	})
	if resp != nil {
		c.observe(resp)
	}
	if err != nil {
		if resp == nil || resp.StatusCode == http.StatusSwitchingProtocols {
			return nil, nil, fmt.Errorf("%s: %s: %w", op, c.host, err)
		}
		if verr := checkVersion(c.host, resp); verr != nil {
			return nil, nil, fmt.Errorf("%s: %w", op, verr)
		}
		if regional {
			if r, ok := c.routeOf(resp); ok {
				return nil, &r, nil
			}
		}
		// websocket.Dial keeps at most the first KiB of a refused body.
		body, _ := io.ReadAll(resp.Body)
		return nil, nil, c.refusal(op, c.origin, resp, body)
	}
	if err := checkVersion(c.host, resp); err != nil {
		_ = ws.CloseNow()
		return nil, nil, fmt.Errorf("%s: %w", op, err)
	}
	return via.conn(ctx, ws), nil, nil
}

// route is the edge's answer that a connection goes through a regional
// relay: the relay's origin and the client side's pass.
type route struct{ relay, pass string }

// routeOf reads a route from resp. Only a 200 with the edge's protocol
// version, a relay origin and a pass is one, since a captive portal
// answers 200 too. The relay may use http, on a loopback host, only when
// this client's edge does.
func (c *Client) routeOf(resp *http.Response) (route, bool) {
	r := route{relay: resp.Header.Get(edgeproto.HeaderRegionalRelay), pass: resp.Header.Get(edgeproto.HeaderRegionalPass)}
	if resp.StatusCode != http.StatusOK || resp.Header.Get(edgeproto.HeaderVersion) == "" || r.relay == "" || r.pass == "" {
		return route{}, false
	}
	origin, err := edgeproto.Origin(r.relay)
	if err != nil || strings.HasPrefix(origin, "http:") && !strings.HasPrefix(c.origin, "http:") {
		return route{}, false
	}
	r.relay = origin
	return r, true
}

// follow takes the connection to the regional relay r names, with r's
// pass as the only credential, and returns it once the server's first
// byte came through: a relay that paired the client with a server side
// that died while it waited ends the connection after the upgrade. Its
// errors hold the relay's text, such as the names in its certificate,
// only cleaned, since they reach the terminal even when the edge then
// carries the connection.
func (c *Client) follow(ctx context.Context, op string, r route) (*Conn, error) {
	op += " through a regional relay"
	host := HostOf(r.relay)
	connID, ok := edgeproto.RegionalPassConn(r.pass)
	if !ok {
		return nil, fmt.Errorf("%s: %s sent a pass that names no connection", op, c.host)
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, relayLimit)
	defer cancel()
	var via carrier
	transport := newTransport(relayStageTimeout, via.dialed)
	defer transport.CloseIdleConnections()
	header := http.Header{}
	header.Set("Authorization", "Bearer "+r.pass)
	ws, resp, err := websocket.Dial(ctx, r.relay+edgeproto.RegionalConnPath(connID), &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: transport, CheckRedirect: noRedirect},
		HTTPHeader: header,
	})
	if err != nil {
		if resp == nil || resp.StatusCode == http.StatusSwitchingProtocols {
			return nil, fmt.Errorf("%s: %s: %s", op, host, Clean(err.Error()))
		}
		body, _ := io.ReadAll(resp.Body)
		return nil, c.refusal(op, r.relay, resp, body)
	}
	nc := via.conn(ctx, ws)
	unwatch := context.AfterFunc(ctx, func() { _ = ws.CloseNow() })
	first := bufio.NewReader(nc.Conn)
	_, err = first.Peek(1)
	if expired := !unwatch(); expired || err != nil {
		_ = ws.CloseNow()
		nc.stop()
		if expired {
			return nil, fmt.Errorf("%s: %s passed nothing from the server within %s", op, host, time.Since(start).Round(100*time.Millisecond))
		}
		return nil, fmt.Errorf("%s: %s ended the connection before the server sent anything: %s", op, host, Clean(err.Error()))
	}
	nc.r = first
	return nc, nil
}

// carrier keeps the addresses of the connection a transport opened:
// websocket.NetConn reports placeholders for a dialed socket, and the SSH
// layer parses the real ones as host:port.
type carrier struct {
	mu            sync.Mutex
	local, remote net.Addr
}

func (v *carrier) dialed(conn net.Conn) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.local, v.remote = conn.LocalAddr(), conn.RemoteAddr()
}

// conn is ws as a stream that outlives ctx, with the carrier's addresses.
func (v *carrier) conn(ctx context.Context, ws *websocket.Conn) *Conn {
	v.mu.Lock()
	defer v.mu.Unlock()
	connCtx, stop := context.WithCancel(context.WithoutCancel(ctx))
	nc := websocket.NetConn(connCtx, ws, websocket.MessageBinary)
	return &Conn{Conn: nc, r: nc, local: v.local, remote: v.remote, stop: stop}
}

// Conn is a relayed stream to a server, with the addresses of the
// connection that carries it: to the edge or a regional relay, or to the
// proxy in between.
type Conn struct {
	net.Conn
	// Fallback is the failure of the regional relay the edge named when
	// the connection came through the edge instead, nil otherwise.
	Fallback error

	// r is the stream, or a reader that holds what a regional relay
	// passed on before Dial returned.
	r             io.Reader
	local, remote net.Addr
	stop          context.CancelFunc
}

func (c *Conn) Read(p []byte) (int, error) { return c.r.Read(p) }
func (c *Conn) LocalAddr() net.Addr        { return c.local }
func (c *Conn) RemoteAddr() net.Addr       { return c.remote }

func (c *Conn) Close() error {
	err := c.Conn.Close()
	c.stop()
	return err
}
