package relay

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"net/netip"
	"strconv"
	"strings"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// connectorCSP sandboxes every forwarded response. The relay origin also
// serves the join page, whose script reads secrets from the URL fragment:
// a page a server serves here runs in an opaque origin, with no script,
// and in no frame.
const connectorCSP = "sandbox allow-forms; default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'"

// responseHeaders are the only response headers forwarded. Anything else,
// such as Set-Cookie or Service-Worker-Allowed, is dropped.
var responseHeaders = map[string]bool{
	"Content-Type": true, "Content-Length": true, "Cache-Control": true, "Location": true,
	"Www-Authenticate": true, "X-Accel-Buffering": true,
}

// forwardHeaders trims h, the request headers ReverseProxy passes on: it
// drops Cookie, any X-Forwarded-* the client sent, HeaderBrowser,
// HeaderClientAddr, which it sets to addr, and HeaderRelayOrigin, which it
// sets to origin. ReverseProxy drops hop-by-hop headers but puts
// back Connection, Upgrade and Te; those go too, so no upgrade tunnels
// past responseFilter. Accept-Encoding goes because Content-Encoding does
// not come back.
func forwardHeaders(h http.Header, addr netip.AddrPort, origin string) {
	for k := range h {
		if strings.HasPrefix(k, "X-Forwarded-") {
			delete(h, k)
		}
	}
	for _, k := range []string{"Cookie", "Connection", "Upgrade", "Te", "Accept-Encoding", edgeproto.HeaderClientAddr, edgeproto.HeaderBrowser} {
		h.Del(k)
	}
	if addr.IsValid() {
		h.Set(edgeproto.HeaderClientAddr, addr.String())
	}
	h.Set(edgeproto.HeaderRelayOrigin, origin)
}

// errHTTPLimit refuses an http connection past MaxHTTPConnsPerServer.
var errHTTPLimit = fmt.Errorf("this server already has %d MCP connector requests in progress through the edge; retry shortly",
	edgeproto.MaxHTTPConnsPerServer)

// noMCPEndpoint refuses an http connection to a server whose protocol
// version predates edgeproto.KindHTTP.
type noMCPEndpoint struct{ name, id, agentVersion string }

func (e noMCPEndpoint) Error() string {
	return fmt.Sprintf("server %s (%s) runs cloudfield-server %s, which has no MCP endpoint; upgrade it: sudo cloudfield-server update",
		e.name, e.id, e.agentVersion)
}

// httpLimitQuiet is how long a server's requests go without an
// errHTTPLimit refusal before the next one starts a new burst and is
// logged.
const httpLimitQuiet = time.Minute

// noteHTTPLimit logs the first errHTTPLimit refusal of each burst of
// serverID's, with how many of its requests are in progress and waiting.
func (r *Relay) noteHTTPLimit(serverID string) {
	now := time.Now()
	r.mu.Lock()
	maps.DeleteFunc(r.httpLimited, func(_ string, last time.Time) bool { return now.Sub(last) >= httpLimitQuiet })
	_, burst := r.httpLimited[serverID]
	r.httpLimited[serverID] = now
	inProgress := 0
	if !burst {
		for o := range r.byServer[serverID] {
			if o.kind == edgeproto.KindHTTP {
				inProgress++
			}
		}
	}
	waiting := r.httpWaiting[serverID]
	r.mu.Unlock()
	if !burst {
		slog.Warn("relay: refusing MCP connector requests for the connection limit; logged once until a minute passes without one",
			"server", serverID, "in_progress", inProgress, "waiting", waiting)
	}
}

// admitHTTPLocked returns why reg takes no more http connections, if it
// does not.
func (r *Relay) admitHTTPLocked(reg *registration) error {
	if reg.version < edgeproto.VersionHTTP {
		return noMCPEndpoint{name: reg.name, id: reg.id, agentVersion: reg.agentVersion}
	}
	n := 0
	for o := range r.byServer[reg.id] {
		if o.kind == edgeproto.KindHTTP {
			n++
		}
	}
	if n >= edgeproto.MaxHTTPConnsPerServer {
		return errHTTPLimit
	}
	return nil
}

// serveHTTP forwards one request on an MCP path to the server the path
// names, with its path and query unchanged, and streams the answer back.
// The edge vouches for nothing on it: the server authenticates the
// request.
func (r *Relay) serveHTTP(w http.ResponseWriter, req *http.Request) {
	serverID := req.PathValue("server_id")
	if !edgeproto.ValidServerID(serverID) {
		r.refuseHTTP(w, req, serverID, edgeproto.RefusalUnknownServer)
		return
	}
	body, ok := r.ReadMCPBody(w, req)
	if !ok {
		return
	}
	r.forward(w, req, serverID, body, "", nil)
}

// ReadMCPBody reads a relayed request's body whole, before a connection
// is taken, so a slow client holds none of the server's few. It answers
// the request itself and returns false when the body is too large or
// cannot be read.
func (r *Relay) ReadMCPBody(w http.ResponseWriter, req *http.Request) ([]byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, edgeproto.MaxHTTPBodySize))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		r.countRefusal("MCP request too large")
		http.Error(w, fmt.Sprintf("request body is over the edge's limit of %d bytes", edgeproto.MaxHTTPBodySize),
			http.StatusRequestEntityTooLarge)
		return nil, false
	case err != nil:
		http.Error(w, "read request body: "+err.Error(), http.StatusBadRequest)
		return nil, false
	}
	return body, true
}

// ForwardUniversal forwards req, a request on a universal connector path
// whose body ReadMCPBody read, to serverID, as serveHTTP forwards one on
// the server's own path, with browser, when set, as HeaderBrowser. A
// connected server whose protocol predates edgeproto.VersionUniversalMCP
// is refused with 501.
func (r *Relay) ForwardUniversal(w http.ResponseWriter, req *http.Request, serverID string, body []byte, browser string) {
	r.forward(w, req, serverID, body, browser, func() error {
		r.mu.Lock()
		defer r.mu.Unlock()
		if reg := r.servers[serverID]; reg != nil && reg.version < edgeproto.VersionUniversalMCP {
			return noUniversalEndpoint{name: reg.name, id: reg.id, agentVersion: reg.agentVersion, origin: reg.origin}
		}
		return nil
	})
}

// noUniversalEndpoint refuses a universal connector request to a server
// whose protocol version predates edgeproto.VersionUniversalMCP.
type noUniversalEndpoint struct{ name, id, agentVersion, origin string }

func (e noUniversalEndpoint) Error() string {
	return fmt.Sprintf("server %s (%s) runs cloudfield-server %s, which does not serve the connector at %s%s; upgrade it: sudo cloudfield-server update, "+
		"or use its own connector URL %s%s", e.name, e.id, e.agentVersion, e.origin, edgeproto.PathUniversalMCP, e.origin, edgeproto.MCPPath(e.id))
}

// Version is the protocol version negotiated with the claimed server
// serverID, 0 when it holds no control channel.
func (r *Relay) Version(serverID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	reg := r.servers[serverID]
	if reg == nil || !reg.claimed || reg.ctx.Err() != nil {
		return 0
	}
	return reg.version
}

// forward sends req to serverID once check, when set, passes. While the
// server is away (awaitReturn) the request waits for it, before it is
// sent and again whenever the edge refuses it as not connected before it
// was written to the server. A request written to a server is never sent
// again.
func (r *Relay) forward(w http.ResponseWriter, req *http.Request, serverID string, body []byte, browser string, check func() error) {
	r.countConnector(req, serverID)
	var until time.Time
	if _, err := r.awaitReturn(req.Context(), serverID, &until); err != nil {
		r.refuseHTTP(w, req, serverID, err)
		return
	}
	for {
		if check != nil {
			if err := check(); err != nil {
				r.refuseHTTP(w, req, serverID, err)
				return
			}
		}
		unsent := r.forwardOnce(w, req, serverID, body, browser)
		if unsent == nil {
			return
		}
		back, err := r.awaitReturn(req.Context(), serverID, &until)
		if err != nil || !back {
			r.refuseHTTP(w, req, serverID, cmp.Or(err, unsent))
			return
		}
	}
}

// retiringHeader is edgeproto.HeaderRetiring's value for answers on the
// relay origin origin, empty unless it is retiring.
func (r *Relay) retiringHeader(origin string) string {
	for _, n := range r.notices {
		if n.State == edgeproto.NoticeRetiring && n.Origin == origin {
			return edgeproto.FormatRetiring(n.Replacement, n.Date)
		}
	}
	return ""
}

// connectorUseInterval is the least time between two records of
// connector requests to one server through one relay origin,
// connectorRetry the least time before one that failed is tried again,
// and connectorPruneMin the least size of connectorUsed that drops
// expired entries.
const (
	connectorUseInterval = time.Hour
	connectorRetry       = time.Minute
	connectorPruneMin    = 64
)

type connectorUse struct{ serverID, origin string }

// countConnector counts a connector request to serverID, as it arrives,
// by the relay origin it came in on and the server's protocol version.
func (r *Relay) countConnector(req *http.Request, serverID string) {
	k := ConnectorKey{Origin: r.originOf(req)}
	r.mu.Lock()
	if reg := r.servers[serverID]; reg != nil {
		k.Protocol = reg.version
	}
	r.mu.Unlock()
	r.refusalsMu.Lock()
	r.connectorMap[k]++
	r.refusalsMu.Unlock()
}

// noteConnector records, with a ConnectorRecorder, a connector request
// through origin that the edge sent on to reg, the claimed server's
// registration that admitted its connection: at most once a
// connectorUseInterval, in the background, and never once the relay is
// closing.
func (r *Relay) noteConnector(ctx context.Context, reg *registration, origin string) {
	if r.connectors == nil {
		return
	}
	use := connectorUse{reg.id, origin}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closing || now.Sub(r.connectorUsed[use]) < connectorUseInterval {
		return
	}
	if len(r.connectorUsed) >= r.connectorPruneAt {
		maps.DeleteFunc(r.connectorUsed, func(_ connectorUse, at time.Time) bool { return now.Sub(at) >= connectorUseInterval })
		r.connectorPruneAt = max(2*len(r.connectorUsed), connectorPruneMin)
	}
	r.connectorUsed[use] = now
	r.recording.Go(func() { r.recordConnector(context.WithoutCancel(ctx), use, now) })
}

// recordConnector writes use, reserved at reserved in connectorUsed. A
// failed write keeps the reservation for connectorRetry only, so the next
// request after that tries again.
func (r *Relay) recordConnector(ctx context.Context, use connectorUse, reserved time.Time) {
	ctx, cancel := context.WithTimeout(ctx, directoryTimeout)
	defer cancel()
	err := r.connectors.ConnectorUsed(ctx, use.serverID, use.origin)
	if err == nil {
		return
	}
	slog.Warn("relay: connector request not recorded", "server", use.serverID, "origin", use.origin, "error", err)
	r.mu.Lock()
	if r.connectorUsed[use].Equal(reserved) {
		r.connectorUsed[use] = time.Now().Add(connectorRetry - connectorUseInterval)
	}
	r.mu.Unlock()
}

// forwardOnce sends req to serverID and writes the answer, or the
// refusal, to w. It writes nothing and returns the refusal when the edge
// refused the request as not connected before it was written to the
// server.
func (r *Relay) forwardOnce(w http.ResponseWriter, req *http.Request, serverID string, body []byte, browser string) error {
	client := req
	ctx, cancel := context.WithCancelCause(req.Context())
	defer cancel(nil)
	cw := &connWait{r: r, serverID: serverID, cancel: cancel}
	defer cw.got(false)
	// admitted is the registration that admitted the connection the
	// request goes out on: only a claimed server's admits one.
	var admitted *registration
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GetConn: func(string) { cw.wait() },
		GotConn: func(info httptrace.GotConnInfo) {
			if h, ok := info.Conn.(*httpConn); ok {
				admitted = h.c.reg
			}
			cw.got(true)
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil && admitted != nil {
				r.noteConnector(client.Context(), admitted, r.originOf(client))
			}
		},
	})
	req = req.WithContext(ctx)
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	addr, origin := clientAddr(req.RemoteAddr), r.originOf(client)
	retiring := r.retiringHeader(origin)
	var unsent error
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			// The client's Host does not pass: the request names the server.
			pr.Out.URL.Scheme, pr.Out.URL.Host, pr.Out.Host = "http", serverID, ""
			// Sent with its length, the body carries none of the client's
			// trailers: net/http writes them only on a chunked body.
			pr.Out.TransferEncoding = nil
			forwardHeaders(pr.Out.Header, addr, origin)
			if browser != "" {
				pr.Out.Header.Set(edgeproto.HeaderBrowser, browser)
			}
		},
		Transport:     r.http,
		FlushInterval: -1,
		ErrorHandler: func(_ http.ResponseWriter, _ *http.Request, err error) {
			if !cw.connected() && errors.Is(err, edgeproto.RefusalNotConnected) {
				unsent = err
				return
			}
			// A 1xx answer before the failure cleared the header map.
			if retiring != "" {
				w.Header().Set(edgeproto.HeaderRetiring, retiring)
			}
			r.refuseHTTP(w, client, serverID, err)
		},
	}
	proxy.ServeHTTP(&responseFilter{ResponseWriter: w, retiring: retiring}, req)
	return unsent
}

// connWait is one forwarded request's wait for a connection of its
// server, from each attempt's GetConn to its GotConn: a transport retry
// waits again, for at most httpConnWait each time. At most
// MaxHTTPWaitersPerServer requests wait on a server, so the bodies they
// hold stay bounded.
type connWait struct {
	r        *Relay
	serverID string
	cancel   context.CancelCauseFunc
	// timer, waiting and conn are guarded by r.mu. conn is set once the
	// request got a connection, after which it may have been written.
	timer   *time.Timer
	waiting bool
	conn    bool
}

func (c *connWait) wait() {
	c.r.mu.Lock()
	defer c.r.mu.Unlock()
	if c.waiting {
		return
	}
	if c.r.httpWaiting[c.serverID] >= edgeproto.MaxHTTPWaitersPerServer {
		c.cancel(errHTTPLimit)
		return
	}
	c.r.httpWaiting[c.serverID]++
	c.waiting = true
	c.timer = time.AfterFunc(c.r.httpConnWait, func() { c.cancel(errHTTPLimit) })
}

func (c *connWait) got(conn bool) {
	c.r.mu.Lock()
	defer c.r.mu.Unlock()
	c.conn = c.conn || conn
	if !c.waiting {
		return
	}
	c.waiting = false
	c.timer.Stop()
	c.r.doneWaitingLocked(c.serverID)
}

func (c *connWait) connected() bool {
	c.r.mu.Lock()
	defer c.r.mu.Unlock()
	return c.conn
}

func (r *Relay) doneWaitingLocked(serverID string) {
	if r.httpWaiting[serverID]--; r.httpWaiting[serverID] == 0 {
		delete(r.httpWaiting, serverID)
	}
}

// awaitReturn holds a request to serverID while the server is away, until
// it enrolls again or returnWait has passed since it left, and reports
// whether it came back. It holds one the same way while a Waker starts the
// server for an ssh connection; a request starts no server itself, since
// the edge authenticates none. until is the request's deadline, set by its first
// wait, so a server that leaves again does not hold it longer. It returns
// RefusalNotConnected for a request past MaxHTTPWaitersPerServer, and the
// context's error once the client gave up.
func (r *Relay) awaitReturn(ctx context.Context, serverID string, until *time.Time) (bool, error) {
	now := time.Now()
	r.mu.Lock()
	var back <-chan struct{}
	var deadline time.Time
	if a := r.awayLocked(serverID, now); a != nil {
		back, deadline = a.back, a.since.Add(r.returnWait)
	} else if w := r.wakes[serverID]; w != nil {
		back, deadline = w.back, w.until
	}
	if back == nil || r.closing {
		r.mu.Unlock()
		return false, nil
	}
	if until.IsZero() || deadline.Before(*until) {
		*until = deadline
	}
	if !until.After(now) {
		r.mu.Unlock()
		return false, nil
	}
	if r.httpWaiting[serverID] >= edgeproto.MaxHTTPWaitersPerServer {
		r.mu.Unlock()
		return false, edgeproto.RefusalNotConnected
	}
	r.httpWaiting[serverID]++
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.doneWaitingLocked(serverID)
		r.mu.Unlock()
	}()
	t := time.NewTimer(until.Sub(now))
	defer t.Stop()
	select {
	case <-back:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	case <-t.C:
	case <-r.ctx.Done():
	}
	return false, nil
}

// refuseHTTP answers a request that reached no server, or whose server's
// answer failed before it started, in plain text.
func (r *Relay) refuseHTTP(w http.ResponseWriter, req *http.Request, serverID string, err error) {
	if req.Context().Err() != nil {
		return
	}
	var old noMCPEndpoint
	var oldUniversal noUniversalEndpoint
	var ref edgeproto.Refusal
	var sref serverRefusal
	status, text := http.StatusBadGateway, ""
	switch {
	case errors.As(err, &old):
		r.countRefusal("no MCP endpoint")
		status, text = http.StatusNotImplemented, old.Error()
	case errors.As(err, &oldUniversal):
		r.countRefusal("no universal MCP endpoint")
		status, text = http.StatusNotImplemented, oldUniversal.Error()
	case errors.Is(err, errHTTPLimit):
		r.countRefusal("MCP connection limit")
		r.noteHTTPLimit(serverID)
		w.Header().Set("Retry-After", strconv.Itoa(int(edgeproto.HTTPShortCall/time.Second)))
		status, text = http.StatusServiceUnavailable, err.Error()
	case errors.Is(err, edgeproto.RefusalNotConnected):
		ctx, cancel := context.WithTimeout(req.Context(), directoryTimeout)
		if kerr := r.dir.Known(ctx, serverID); kerr != nil {
			err = kerr
		}
		cancel()
		status, text = r.refusal(err)
	case errors.As(err, &ref), errors.As(err, &sref):
		status, text = r.refusal(err)
	default:
		r.countRefusal("MCP request failed")
		text = "the server's answer failed: " + err.Error()
	}
	http.Error(w, text, status)
}

// dialHTTP opens an http connection to the server addr names,
// "<server id>:80", for the pool.
func (r *Relay) dialHTTP(ctx context.Context, _, addr string) (net.Conn, error) {
	serverID, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	c, server, err := r.open(ctx, edgeproto.KindHTTP, serverID, edgeproto.Account{}, edgeproto.Device{}, netip.AddrPort{}, "", false)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	c.spliced = true
	r.mu.Unlock()
	context.AfterFunc(c.ctx, func() { _ = server.Close() })
	return &httpConn{Conn: server, r: r, c: c}, nil
}

// httpConn is the server end of an http connection, as the pool holds it.
// Its bytes count against the egress budget and are paced once the
// budget is spent, as a splice's are.
type httpConn struct {
	net.Conn
	r *Relay
	c *relayConn
}

func (h *httpConn) Read(p []byte) (int, error) {
	throttled := h.r.throttled()
	if throttled {
		p = p[:min(len(p), throttledChunk)]
	}
	n, err := h.Conn.Read(p)
	if n > 0 {
		if throttled && !h.r.throttle(h.c, n) {
			return 0, context.Cause(h.c.ctx)
		}
		h.r.count(n)
	}
	return n, err
}

func (h *httpConn) Write(p []byte) (int, error) {
	month := h.r.count(len(p))
	n, err := h.Conn.Write(p)
	if n < len(p) {
		h.r.giveBack(len(p)-n, month)
	}
	return n, err
}

// Close ends c, which closes the data socket.
func (h *httpConn) Close() error {
	h.c.cancel(errSpliceDone)
	h.r.drop(h.c)
	return nil
}

// responseFilter writes a server's answer with only responseHeaders and
// the CSP stamp, and retiring, when set, as edgeproto.HeaderRetiring. It
// drops 1xx responses and trailers, which ReverseProxy writes with
// whatever headers the server sent.
type responseFilter struct {
	http.ResponseWriter
	retiring string
	wrote    bool
}

// Header is a scratch map once the header is written, so nothing set
// after it becomes a trailer.
func (f *responseFilter) Header() http.Header {
	if f.wrote {
		return http.Header{}
	}
	return f.ResponseWriter.Header()
}

func (f *responseFilter) WriteHeader(code int) {
	if f.wrote || code < http.StatusOK {
		return
	}
	f.wrote = true
	h := f.ResponseWriter.Header()
	for k := range h {
		if !responseHeaders[k] {
			delete(h, k)
		}
	}
	h.Set("Content-Security-Policy", connectorCSP)
	if f.retiring != "" {
		h.Set(edgeproto.HeaderRetiring, f.retiring)
	}
	f.ResponseWriter.WriteHeader(code)
}

func (f *responseFilter) Write(p []byte) (int, error) {
	f.WriteHeader(http.StatusOK)
	return f.ResponseWriter.Write(p)
}

func (f *responseFilter) Unwrap() http.ResponseWriter { return f.ResponseWriter }
