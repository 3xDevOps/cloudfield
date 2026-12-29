// Package regional is a regional relay. It takes the two sides of one
// relayed connection, the client's socket and the server's, each with a
// pass the edge signed, pairs them by connection id and copies bytes
// between them without decrypting them. It holds the edge's public key, or
// two while the edge changes its key, and nothing else: no database, no
// account and no token. docs/edge.md,
// "Regional relays", describes running one.
package regional

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/cloudfield-ai/cloudfield/internal/edge/addrlimit"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/version"
)

// Config configures a Relay.
type Config struct {
	// Origin is the relay's own origin, written as
	// edgeproto.CanonicalOrigin writes it, as every pass names it.
	Origin string
	// EdgeKeys are the public keys a pass may be signed with: the edge's,
	// and while it changes its key the other. The relay reports them in
	// this order.
	EdgeKeys []ed25519.PublicKey
}

const (
	// copyBufferSize bounds what a copy holds per direction: it reads again
	// only after the previous read was written, so a side that stops
	// reading stalls the other through TCP flow control.
	copyBufferSize = 32 << 10
	// copyGrace is how long Shutdown lets copies end on their own before
	// it closes them, as long as the edge gives its own.
	copyGrace = 2 * time.Second
	// passRefusedQuiet is how long the relay refuses no pass before the
	// next refusal starts a new burst and is logged.
	passRefusedQuiet = time.Minute
	stopping         = "regional relay is stopping"
	clientMissing    = "client did not attach"
)

// Compression is off: the streams are already encrypted end to end, and
// compressing attacker-influenced data beside secrets is how CRIME works.
var acceptOptions = &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled}

// Relay is a regional relay. Serve Handler on Listener.
type Relay struct {
	origin       string
	host         string
	keys         []ed25519.PublicKey
	fingerprints []string
	addrs        *addrlimit.Limiter
	// attachDeadline is how long one side waits for the other.
	attachDeadline time.Duration

	// draining is closed when Shutdown starts, under mu, so a copy that
	// starts under mu while it is open is one Shutdown waits for. ctx ends
	// once the copies had their grace, which closes them.
	draining chan struct{}
	ctx      context.Context
	stop     context.CancelFunc
	copies   sync.WaitGroup

	mu    sync.Mutex
	links map[string]*link
	// passRefusedAt is when a pass was last refused, for passRefusedQuiet.
	passRefusedAt time.Time
	refusals      map[string]uint64

	bytes atomic.Uint64
}

// link is one connection id while a side of it is at the relay. Its
// fields but parked are guarded by Relay.mu.
type link struct {
	// server and client are set while a socket of that side holds the
	// link: one socket per side at a time.
	server, client bool
	// copying is set while the two sides are paired.
	copying bool
	// parked hands the accepted server side to the client side that takes
	// it. Only the server that holds the link sends on it, and it takes
	// back what no client took, so a send never blocks.
	parked chan *parkedServer
}

// parkedServer is an accepted server side; done is closed once the client
// side that took it no longer uses it.
type parkedServer struct {
	ws   *websocket.Conn
	done chan struct{}
}

// refusal is a side the relay refused: the status and text it answers,
// and the reason the refusal metric counts it under.
type refusal struct {
	status       int
	reason, text string
}

var refusalDraining = refusal{http.StatusServiceUnavailable, "draining", stopping}

// New returns a regional relay for cfg.
func New(cfg Config) *Relay {
	if len(cfg.EdgeKeys) == 0 {
		panic("regional: a relay with no edge key would take every pass")
	}
	ctx, stop := context.WithCancel(context.Background())
	var fingerprints []string
	for _, k := range cfg.EdgeKeys {
		fingerprints = append(fingerprints, edgeproto.EdgeKeyFingerprint(k))
	}
	return &Relay{
		origin:         cfg.Origin,
		host:           edgeproto.OriginHost(cfg.Origin),
		keys:           slices.Clone(cfg.EdgeKeys),
		fingerprints:   fingerprints,
		addrs:          addrlimit.New(addrlimit.MaxOpen),
		attachDeadline: edgeproto.AttachDeadline,
		draining:       make(chan struct{}),
		ctx:            ctx,
		stop:           stop,
		links:          map[string]*link{},
		refusals:       map[string]uint64{},
	}
}

// Listener wraps the relay's public listener ln: an address block
// (edgeproto.RateLimitKey) holds at most addrlimit.MaxOpen open
// connections, and one more is closed as soon as it is accepted.
func (r *Relay) Listener(ln net.Listener) net.Listener {
	return r.addrs.Listener(ln, func() { r.countRefusal("too many connections from one address") })
}

// Handler serves /healthz on any host, and the relay's info and
// connection paths on the relay's own host.
func (r *Relay) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+edgeproto.PathRegionalInfo, r.serveInfo)
	mux.HandleFunc("GET "+edgeproto.PathRegionalConn, r.serveConn)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet && req.URL.Path == "/healthz" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = io.WriteString(w, "ok\n")
			return
		}
		if host := edgeproto.RequestHost(req); host != r.host {
			http.Error(w, fmt.Sprintf("this regional relay serves %s, not the host %q", r.origin, host), http.StatusMisdirectedRequest)
			return
		}
		mux.ServeHTTP(w, req)
	})
}

func (r *Relay) serveInfo(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(edgeproto.RegionalInfo{
		Release: version.Version, Origin: r.origin, Fingerprint: r.fingerprints[0], Fingerprints: r.fingerprints,
		Time: time.Now().UTC(), Draining: r.isDraining(), RelayedBytes: r.bytes.Load(),
	})
}

// serveConn takes one side of a connection, the side its pass names.
func (r *Relay) serveConn(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("conn_id")
	signed, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
	if !ok {
		r.refuse(w, refusal{http.StatusForbidden, "pass refused", "pass refused: send the pass as Authorization: Bearer <pass>"})
		return
	}
	pass, err := r.verify(signed, id)
	if err != nil {
		r.notePassRefused(req.RemoteAddr, err)
		r.refuse(w, refusal{http.StatusForbidden, "pass refused", "pass refused: " + err.Error()})
		return
	}
	l, ref := r.hold(id, pass.Side)
	if ref != nil {
		r.refuse(w, *ref)
		return
	}
	defer r.release(id, l, pass.Side)
	if pass.Side == edgeproto.SideServer {
		r.park(w, req, l)
		return
	}
	r.pair(w, req, l)
}

// verify checks signed as a pass for this relay and the connection id
// under each key the relay holds. A pass whose signature verifies under a
// key is judged by that key's answer alone.
func (r *Relay) verify(signed, id string) (edgeproto.RegionalPass, error) {
	var pass edgeproto.RegionalPass
	var err error
	for _, key := range r.keys {
		pass, err = edgeproto.VerifyRegionalPass(key, signed, edgeproto.RegionalPassScope{Relay: r.origin, ConnID: id}, time.Now())
		if !errors.Is(err, edgeproto.ErrGrantSignature) {
			break
		}
	}
	return pass, err
}

// hold takes side of the connection id for one socket.
func (r *Relay) hold(id, side string) (*link, *refusal) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isDraining() {
		return nil, &refusalDraining
	}
	l := r.links[id]
	if l == nil {
		l = &link{parked: make(chan *parkedServer, 1)}
		r.links[id] = l
	}
	held := &l.client
	if side == edgeproto.SideServer {
		held = &l.server
	}
	if *held {
		return nil, &refusal{http.StatusTooManyRequests, string(edgeproto.RefusalConnLimit),
			fmt.Sprintf("%s: the %s side of connection %s is at this relay already", edgeproto.RefusalConnLimit, side, id)}
	}
	*held = true
	return l, nil
}

func (r *Relay) release(id string, l *link, side string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if side == edgeproto.SideServer {
		l.server = false
	} else {
		l.client, l.copying = false, false
	}
	if !l.server && !l.client {
		delete(r.links, id)
	}
}

// park accepts the server side at once and waits attachDeadline for the
// client side to take it, then until the client side is done with it. A
// server side no client took is closed.
func (r *Relay) park(w http.ResponseWriter, req *http.Request, l *link) {
	ws, err := websocket.Accept(w, req, acceptOptions)
	if err != nil {
		return
	}
	p := &parkedServer{ws: ws, done: make(chan struct{})}
	l.parked <- p
	t := time.NewTimer(r.attachDeadline)
	defer t.Stop()
	code, reason := websocket.StatusPolicyViolation, clientMissing
	select {
	case <-p.done:
		return
	case <-t.C:
	case <-r.draining:
		code, reason = websocket.StatusGoingAway, stopping
	}
	select {
	case <-l.parked:
		if code == websocket.StatusPolicyViolation {
			r.countRefusal(clientMissing)
		}
		_ = ws.Close(code, reason)
	case <-p.done:
	}
}

// pair waits attachDeadline for the server side, then accepts the client
// side and copies between the two. Until the server side is there the
// client side is not accepted, so each refusal is a plain status.
func (r *Relay) pair(w http.ResponseWriter, req *http.Request, l *link) {
	t := time.NewTimer(r.attachDeadline)
	defer t.Stop()
	var p *parkedServer
	select {
	case p = <-l.parked:
	case <-t.C:
		r.refuse(w, refusal{http.StatusGatewayTimeout, string(edgeproto.RefusalNotAttached), string(edgeproto.RefusalNotAttached)})
		return
	case <-r.draining:
		r.refuse(w, refusalDraining)
		return
	case <-req.Context().Done():
		return
	}
	defer close(p.done)
	r.mu.Lock()
	draining := r.isDraining()
	if !draining {
		l.copying = true
		r.copies.Add(1)
	}
	r.mu.Unlock()
	if draining {
		r.refuse(w, refusalDraining)
		// The close handshake can wait seconds on a silent peer; the client
		// gets its 503 as soon as this returns.
		go func() { _ = p.ws.Close(websocket.StatusGoingAway, stopping) }()
		return
	}
	defer r.copies.Done()
	client, err := websocket.Accept(w, req, acceptOptions)
	if err != nil {
		go func() { _ = p.ws.Close(websocket.StatusPolicyViolation, clientMissing) }()
		return
	}
	r.copy(client, p.ws)
}

// copy copies between client and server until either side ends, then
// closes both: normally, or as going away once Shutdown's grace is over.
func (r *Relay) copy(client, server *websocket.Conn) {
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	context.AfterFunc(ctx, func() {
		code, reason := websocket.StatusNormalClosure, ""
		if r.ctx.Err() != nil {
			code, reason = websocket.StatusGoingAway, stopping
		}
		go func() { _ = client.Close(code, reason) }()
		_ = server.Close(code, reason)
	})
	// Not bound to ctx: a websocket.NetConn whose context ends drops its
	// socket without a close frame.
	a := websocket.NetConn(context.Background(), client, websocket.MessageBinary)
	b := websocket.NetConn(context.Background(), server, websocket.MessageBinary)
	done := make(chan struct{})
	go func() {
		r.pipe(b, a)
		cancel()
		close(done)
	}()
	r.pipe(a, b)
	cancel()
	<-done
}

// pipe copies src to dst and counts what it writes.
func (r *Relay) pipe(dst, src net.Conn) {
	// Neither side is an io.WriterTo and byteCounter hides any
	// io.ReaderFrom, so io.CopyBuffer writes each read before the next.
	_, _ = io.CopyBuffer(byteCounter{dst, &r.bytes}, src, make([]byte, copyBufferSize))
}

// byteCounter adds the bytes it writes to n.
type byteCounter struct {
	w io.Writer
	n *atomic.Uint64
}

func (c byteCounter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n.Add(uint64(n))
	return n, err
}

// Shutdown refuses new sides, closes the server sides no client took,
// gives copies copyGrace to end on their own and then closes them. It
// returns once every copy ended, or when ctx ends.
func (r *Relay) Shutdown(ctx context.Context) {
	r.mu.Lock()
	close(r.draining)
	r.mu.Unlock()
	copied := make(chan struct{})
	go func() {
		r.copies.Wait()
		close(copied)
	}()
	grace := time.NewTimer(copyGrace)
	defer grace.Stop()
	select {
	case <-copied:
	case <-grace.C:
	case <-ctx.Done():
	}
	r.stop()
	select {
	case <-copied:
	case <-ctx.Done():
	}
}

func (r *Relay) isDraining() bool {
	select {
	case <-r.draining:
		return true
	default:
		return false
	}
}

// Metrics is a snapshot of the relay's counters.
type Metrics struct {
	// Draining is set once Shutdown started.
	Draining bool
	// Splices counts connections whose two sides are paired, and Waiting
	// the sides waiting for the other.
	Splices int
	Waiting int
	// BytesRelayed counts the bytes copied, both directions together,
	// since the relay started.
	BytesRelayed uint64
	// Refusals counts refused sides and connections by reason.
	Refusals map[string]uint64
}

// Metrics returns the relay's counters.
func (r *Relay) Metrics() Metrics {
	m := Metrics{BytesRelayed: r.bytes.Load()}
	r.mu.Lock()
	defer r.mu.Unlock()
	m.Draining = r.isDraining()
	for _, l := range r.links {
		switch {
		case l.copying:
			m.Splices++
		case l.server && l.client:
			m.Waiting += 2
		default:
			m.Waiting++
		}
	}
	m.Refusals = maps.Clone(r.refusals)
	return m
}

func (r *Relay) countRefusal(reason string) {
	r.mu.Lock()
	r.refusals[reason]++
	r.mu.Unlock()
}

func (r *Relay) refuse(w http.ResponseWriter, f refusal) {
	r.countRefusal(f.reason)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(f.status)
	_ = json.NewEncoder(w).Encode(edgeproto.ErrorBody{Error: f.text})
}

// notePassRefused logs the first refused pass of each burst: refusals
// come from whoever reaches the relay, and must not fill its log.
func (r *Relay) notePassRefused(addr string, err error) {
	now := time.Now()
	r.mu.Lock()
	quiet := now.Sub(r.passRefusedAt) >= passRefusedQuiet
	r.passRefusedAt = now
	r.mu.Unlock()
	if quiet {
		slog.Warn("regional: refusing a pass; logged once until a minute passes without a refused pass", "client", addr, "error", err)
	}
}
