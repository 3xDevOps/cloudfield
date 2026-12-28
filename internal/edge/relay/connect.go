package relay

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/coder/websocket"
)

// relayConn is one client connection, from the open to the end of its
// splice. Cancelling ctx closes it; the cause is the refusal a waiting
// client receives.
type relayConn struct {
	id       string
	kind     string
	serverID string
	account  edgeproto.Account
	deviceID string
	// reg is the control channel c was admitted on.
	reg      *registration
	result   chan string
	attached chan net.Conn
	ctx      context.Context
	cancel   context.CancelCauseFunc
	// ticketHash and spliced are guarded by Relay.mu. ticketHash is
	// cleared when a data socket presents a ticket, so a ticket is tried
	// once.
	ticketHash string
	spliced    bool
	// carrier is the regional relay that carries c, empty when the edge
	// splices it, and pass the client side's pass for it. A carried c has
	// no ticket hash and is never spliced: once its open was sent it stays
	// in Relay.conns until endCarried removes it.
	carrier string
	pass    string
}

// claimGrant is a claim connection the relay opened, which its server
// may report as claimed until expires.
type claimGrant struct {
	serverID string
	account  edgeproto.Account
	expires  time.Time
}

// claimReportWindow is how long after the open a server may report a
// claim connection as claimed: the grant's lifetime, which covers the
// attach deadline and the SSH authentication that checks the code.
const claimReportWindow = edgeproto.GrantTTL

// errConnClosed ends a carried connection whose server reported its end.
var errConnClosed = errors.New("the server reported the connection closed")

// serverRefusal is a refusal whose text the server chose in OpenResult.
type serverRefusal string

func (s serverRefusal) Error() string { return string(s) }

func bearer(req *http.Request) (string, bool) {
	return strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
}

// clientAddr is the client address of remote, a request's RemoteAddr;
// the zero AddrPort when it does not parse.
func clientAddr(remote string) netip.AddrPort {
	ap, _ := netip.ParseAddrPort(remote)
	return ap
}

// refusal counts err and returns the status and text a client receives.
func (r *Relay) refusal(err error) (int, string) {
	var ref edgeproto.Refusal
	var sref serverRefusal
	switch {
	case errors.As(err, &sref):
		r.countRefusal("refused by server")
		return http.StatusForbidden, string(sref)
	case errors.As(err, &ref):
		r.countRefusal(string(ref))
		return ref.Status(), string(ref)
	}
	if errors.Is(err, errUnchecked) {
		r.countRefusal("internal error")
		return http.StatusServiceUnavailable, errUnchecked.Error()
	}
	r.countRefusal("internal error")
	slog.Error("relay: connection failed", "error", err)
	return http.StatusInternalServerError, "internal error"
}

func writeError(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(edgeproto.ErrorBody{Error: text})
}

func (r *Relay) refuse(w http.ResponseWriter, err error) {
	status, text := r.refusal(err)
	writeError(w, status, text)
}

// serveConnect opens one relayed connection of kind: an ssh connection
// by a member, or a claim connection to a server without an owner.
func (r *Relay) serveConnect(w http.ResponseWriter, req *http.Request, kind string) {
	w.Header().Set(edgeproto.HeaderVersion, strconv.Itoa(edgeproto.Version))
	if v := req.Header.Get(edgeproto.HeaderVersion); v != "" {
		n, err := strconv.Atoi(v)
		if err == nil {
			err = edgeproto.CheckVersion(n)
		}
		if err != nil {
			r.countRefusal("upgrade required")
			writeError(w, http.StatusUpgradeRequired, fmt.Sprintf("%s %q: %v", edgeproto.HeaderVersion, v, err))
			return
		}
	}
	token, ok := bearer(req)
	if !ok {
		r.refuse(w, edgeproto.RefusalTokenRequired)
		return
	}
	if !edgeproto.ValidToken(token) {
		r.refuse(w, edgeproto.RefusalTokenRevoked)
		return
	}
	serverID := req.PathValue("server_id")
	addr := clientAddr(req.RemoteAddr)
	ctx, cancel := context.WithTimeout(req.Context(), directoryTimeout)
	account, device, err := r.dir.Authenticate(ctx, token)
	switch {
	case err != nil:
	case device.Key == "":
		// A token without a device key cannot carry SSH.
		err = edgeproto.RefusalTokenRequired
	case !edgeproto.ValidServerID(serverID):
		err = edgeproto.RefusalUnknownServer
	case kind == edgeproto.KindClaim:
		err = r.dir.AdmitClaim(ctx, serverID, account, addr.Addr())
	default:
		err = r.dir.Admit(ctx, serverID, account)
	}
	cancel()
	if err != nil {
		r.refuse(w, err)
		return
	}

	regional := kind == edgeproto.KindSSH && req.Header.Get(edgeproto.HeaderRegionalRelay) == edgeproto.RegionalRelayAccept
	c, server, err := r.open(req.Context(), kind, serverID, account, device, addr, token, regional)
	if err != nil {
		if req.Context().Err() == nil {
			r.refuse(w, err)
		}
		return
	}
	if c.carrier != "" {
		slog.Debug("relay: connection handed to a regional relay", "conn", c.id, "server", serverID, "regional", c.carrier)
		r.mu.Lock()
		r.regionals[c.carrier].handoffs++
		r.mu.Unlock()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set(edgeproto.HeaderRegionalRelay, c.carrier)
		w.Header().Set(edgeproto.HeaderRegionalPass, c.pass)
		w.WriteHeader(http.StatusOK)
		return
	}
	ws, err := websocket.Accept(w, req, acceptOptions)
	if err != nil {
		c.cancel(err)
		r.drop(c)
		return
	}
	r.splice(c, spliceSide(c, ws), server)
}

// open registers a connection and attaches its server. An open the
// server's replaced control channel took is sent again on the newer one,
// once: the server reconnecting is still connected. With regional, the
// client follows the edge to a regional relay; a connection one carries
// has no data socket here. When the server reports that it could not
// attach at the relay, or no longer holds the connection there, before the
// client is sent there, the edge opens the connection again and carries it
// itself. With a Waker, an ssh connection to a server that holds no control
// channel waits for the server to enroll (awaitWake) before its first open
// is sent, never after one. A claim connection is admitted only on a
// control channel whose messages are signed, so it waits for the first
// message of the channel it would open on, and again for each newer
// channel that replaces it.
func (r *Relay) open(ctx context.Context, kind, serverID string, account edgeproto.Account, device edgeproto.Device,
	addr netip.AddrPort, token string, regional bool) (*relayConn, net.Conn, error) {
	// sent is set once an open may have gone to the server, and woken once
	// the connection waited for a Waker: only an ssh connection refused for
	// a server that holds no control channel, before any open was sent,
	// waits, and once.
	for retried, sent, woken := false, false, false; ; {
		c, msg, err := r.register(kind, serverID, account, device, addr, regional)
		var pending firstPending
		if errors.As(err, &pending) {
			if err = awaitFirst(ctx, pending.reg); err != nil {
				return nil, nil, err
			}
			continue
		}
		if kind == edgeproto.KindSSH && !sent && !woken && errors.Is(err, edgeproto.RefusalNotConnected) {
			woken = true
			if r.awaitWake(ctx, serverID, account) {
				continue
			}
		}
		if err != nil {
			return nil, nil, err
		}
		sent = true
		var server net.Conn
		if kind == edgeproto.KindHTTP {
			server, err = r.attach(ctx, c, msg)
		} else {
			server, err = r.attachDevice(ctx, c, msg, token)
		}
		switch {
		case err == nil:
			return c, server, nil
		case errors.Is(err, errConnClosed), errors.Is(err, errNotCarried):
			regional = false
			continue
		case !errors.Is(err, errReplaced):
			return nil, nil, err
		case retried:
			return nil, nil, edgeproto.RefusalNotConnected
		}
		retried = true
	}
}

// spliceConn is one side of a splice. Closing it tells that side the
// refusal that ended c, such as the account leaving the server's
// directory, instead of dropping the socket under it.
type spliceConn struct {
	net.Conn
	ws *websocket.Conn
	c  *relayConn
}

// spliceSide returns ws as a side of c's splice. It is not bound to c.ctx:
// a websocket.NetConn whose context ends during a read drops the socket
// without a close frame.
func spliceSide(c *relayConn, ws *websocket.Conn) *spliceConn {
	nc := websocket.NetConn(context.WithoutCancel(c.ctx), ws, websocket.MessageBinary)
	return &spliceConn{Conn: nc, ws: ws, c: c}
}

func (sc *spliceConn) Close() error {
	var ref edgeproto.Refusal
	if errors.As(context.Cause(sc.c.ctx), &ref) {
		return sc.ws.Close(websocket.StatusPolicyViolation, closeReason(ref))
	}
	if errors.Is(context.Cause(sc.c.ctx), errUnchecked) {
		return sc.ws.Close(websocket.StatusInternalError, closeReason(errUnchecked))
	}
	return sc.ws.Close(websocket.StatusNormalClosure, "")
}

// register admits one connection of kind from the client at addr to
// serverID and returns it with the open to send. An http connection has
// no account, device, address or grant. With regional, the regional relay
// the server chose carries the connection when that relay is up and the
// egress budget is not spent: the edge keeps the connection in Relay.conns,
// where everything that ends a connection finds it.
func (r *Relay) register(kind, serverID string, account edgeproto.Account, device edgeproto.Device,
	addr netip.AddrPort, regional bool) (*relayConn, edgeproto.Open, error) {
	c := &relayConn{
		id:       edgeproto.NewConnID(),
		kind:     kind,
		serverID: serverID,
		account:  account,
		deviceID: device.ID,
		result:   make(chan string, 1),
		attached: make(chan net.Conn, 1),
	}
	ticket := edgeproto.NewToken()
	c.ticketHash = edgeproto.HashToken(ticket)
	now := time.Now()
	msg := edgeproto.Open{ConnID: c.id, Ticket: ticket, Kind: kind}
	if addr.IsValid() {
		msg.ClientAddr = addr.String()
	}
	c.ctx, c.cancel = context.WithCancelCause(r.ctx)

	r.mu.Lock()
	reg, err := r.admitLocked(c)
	if err == nil {
		c.reg = reg
		if g := r.regionals[reg.home]; regional && g != nil && g.up && !r.throttled() {
			c.carrier, c.ticketHash = reg.home, ""
		}
		r.addConnLocked(c)
		if kind == edgeproto.KindClaim {
			for id, g := range r.claims {
				if now.After(g.expires) {
					delete(r.claims, id)
				}
			}
			r.claims[c.id] = claimGrant{serverID: serverID, account: account, expires: now.Add(claimReportWindow)}
		}
	}
	r.mu.Unlock()
	if err == nil && kind != edgeproto.KindHTTP {
		// The issuer is the origin the server enrolled at, which it checks
		// every grant against, not the one the client came in on.
		msg.Grant, err = edgeproto.SignGrant(r.key, edgeproto.Grant{
			Issuer:      reg.origin,
			ServerID:    serverID,
			ConnID:      c.id,
			Kind:        kind,
			Account:     account,
			DeviceID:    device.ID,
			DeviceKey:   device.Key,
			DeviceLabel: device.Label,
			IssuedAt:    now,
			ExpiresAt:   now.Add(edgeproto.GrantTTL),
		})
	}
	if err == nil && c.carrier != "" {
		msg.RegionalRelay = c.carrier
		pass := edgeproto.RegionalPass{Relay: c.carrier, ConnID: c.id, Side: edgeproto.SideServer, IssuedAt: now, ExpiresAt: now.Add(edgeproto.GrantTTL)}
		if msg.RegionalPass, err = edgeproto.SignRegionalPass(r.key, pass); err == nil {
			pass.Side = edgeproto.SideClient
			c.pass, err = edgeproto.SignRegionalPass(r.key, pass)
		}
	}
	if err != nil {
		c.cancel(err)
		r.drop(c)
		return nil, edgeproto.Open{}, err
	}
	return c, msg, nil
}

// endCarried runs once the carried connection c is cancelled, whatever
// cancelled it, after await sent its open or failed to. In one hold of
// Relay.mu it removes c and reads the control channel c's server holds
// now, then has the server close its side, unless the server reported the
// end itself or the edge is stopping. A close the control channel does not take ends that channel,
// as an open does: the server then enrolls again and learns from Carried
// that the edge no longer holds c.
func (r *Relay) endCarried(c *relayConn) {
	r.mu.Lock()
	r.removeConnLocked(c)
	reg := r.servers[c.serverID]
	closing := r.closing
	r.mu.Unlock()
	if closing || reg == nil || reg.version < edgeproto.VersionRegionalRelay || errors.Is(context.Cause(c.ctx), errConnClosed) {
		return
	}
	if err := reg.send(edgeproto.CloseConn{ConnID: c.id}); err != nil {
		if reg.ctx.Err() == nil {
			slog.Info("relay: close of a carried connection not delivered; closing the control channel", "server", reg.id, "conn", c.id, "error", err)
		}
		r.unregister(reg, err)
	}
}

// attachDevice is attach for a connection of the device holding token.
// Revoking a device deletes its token and then closes the device's
// connections in r.conns. c is in r.conns already, so a revocation that
// raced serveConnect's token check is caught by that close or by this
// check; a directory or an owner that changed since serveConnect admitted
// an ssh connection is caught by revoke or by the second check here.
func (r *Relay) attachDevice(ctx context.Context, c *relayConn, msg edgeproto.Open, token string) (net.Conn, error) {
	actx, cancel := context.WithTimeout(ctx, directoryTimeout)
	_, _, err := r.dir.Authenticate(actx, token)
	cancel()
	if err == nil && c.kind == edgeproto.KindSSH {
		actx, cancel = context.WithTimeout(ctx, directoryTimeout)
		refusal, checkErr := r.admitted(actx, c)
		cancel()
		if err = refusal; checkErr != nil {
			err = errUnchecked
			// A client that went away is no fault of the store's.
			if ctx.Err() == nil {
				slog.Warn("relay: access of an opening connection not checked; refusing it", "server", c.serverID, "conn", c.id, "error", checkErr)
			}
		}
	}
	if err != nil {
		c.cancel(err)
		r.drop(c)
		return nil, err
	}
	return r.attach(ctx, c, msg)
}

// attach sends msg to c's server and returns the data socket it attaches.
func (r *Relay) attach(ctx context.Context, c *relayConn, msg edgeproto.Open) (net.Conn, error) {
	server, err := r.await(ctx, c.reg, c, msg)
	if err != nil {
		c.cancel(err)
		r.drop(c)
		return nil, err
	}
	return server, nil
}

// admitLocked returns the registration c opens on, or the limit it
// exceeds. A server that is not claimed takes claim connections only.
func (r *Relay) admitLocked(c *relayConn) (*registration, error) {
	reg := r.servers[c.serverID]
	if r.closing || reg == nil || reg.ctx.Err() != nil {
		return nil, edgeproto.RefusalNotConnected
	}
	if !reg.claimed && c.kind != edgeproto.KindClaim {
		return nil, edgeproto.RefusalNotClaimed
	}
	if c.kind == edgeproto.KindClaim {
		if reg.claimsClosed {
			return nil, edgeproto.RefusalLeaving
		}
		if err := claimRefusalLocked(reg); err != nil {
			return nil, err
		}
	}
	if c.kind == edgeproto.KindHTTP {
		if err := r.admitHTTPLocked(reg); err != nil {
			return nil, err
		}
		return reg, nil
	}
	perServer, perDevice := 0, 0
	for o := range r.byServer[c.serverID] {
		if o.kind != edgeproto.KindHTTP {
			perServer++
		}
	}
	for o := range r.byDevice[c.deviceID] {
		// A carried connection ends when its server says so, so it counts
		// against its device only at that server: a server that never
		// reports an end cannot keep the device from the others.
		if o.carrier == "" || o.serverID == c.serverID {
			perDevice++
		}
	}
	if perServer >= edgeproto.MaxSSHConnsPerServer || perDevice >= edgeproto.MaxConnsPerDevice {
		return nil, edgeproto.RefusalConnLimit
	}
	return reg, nil
}

// await sends msg on reg and waits for c's data socket, or, for a carried
// c, which has none, for the server to accept the open while the edge
// still holds c. It fails with errReplaced when the server enrolled again
// before or after the send, and otherwise drops reg when the open cannot
// be written to it: a control channel that takes no writes is dead,
// whatever its idle timer says.
func (r *Relay) await(ctx context.Context, reg *registration, c *relayConn, msg edgeproto.Open) (net.Conn, error) {
	err := reg.send(msg)
	if c.carrier != "" {
		// Attached after the send: the server never reads the close of a
		// connection before its open.
		context.AfterFunc(c.ctx, func() { r.endCarried(c) })
	}
	if err != nil {
		if errors.Is(ended(reg), errReplaced) {
			return nil, errReplaced
		}
		slog.Info("relay: open not delivered; closing the control channel", "server", reg.id, "error", err)
		r.unregister(reg, err)
		return nil, edgeproto.RefusalNotConnected
	}
	deadline := time.NewTimer(r.attachDeadline)
	defer deadline.Stop()
	for {
		select {
		case server := <-c.attached:
			return server, nil
		case text := <-c.result:
			if text != "" {
				return nil, serverRefusal(text)
			}
			if c.carrier != "" {
				// A carried c that ended while its open was out has no
				// record any more: the client gets no route.
				if c.ctx.Err() != nil {
					return nil, context.Cause(c.ctx)
				}
				return nil, nil
			}
		case <-deadline.C:
			return nil, edgeproto.RefusalNotAttached
		case <-reg.ctx.Done():
			return nil, ended(reg)
		case <-c.ctx.Done():
			return nil, context.Cause(c.ctx)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// ended is why an open on the ended reg failed.
func ended(reg *registration) error {
	if errors.Is(context.Cause(reg.ctx), errReplaced) {
		return errReplaced
	}
	return edgeproto.RefusalNotConnected
}

func (r *Relay) drop(c *relayConn) {
	r.mu.Lock()
	r.removeConnLocked(c)
	r.mu.Unlock()
}

// connIndex holds connections by a key. It keeps no empty set.
type connIndex map[string]map[*relayConn]struct{}

func (x connIndex) add(key string, c *relayConn) {
	if x[key] == nil {
		x[key] = map[*relayConn]struct{}{}
	}
	x[key][c] = struct{}{}
}

func (x connIndex) remove(key string, c *relayConn) {
	delete(x[key], c)
	if len(x[key]) == 0 {
		delete(x, key)
	}
}

// conns yields the connections under key as they are when it is ranged
// over.
func (x connIndex) conns(key string) iter.Seq[*relayConn] {
	return func(yield func(*relayConn) bool) {
		for c := range x[key] {
			if !yield(c) {
				return
			}
		}
	}
}

func (r *Relay) addConnLocked(c *relayConn) {
	r.conns[c.id] = c
	r.byServer.add(c.serverID, c)
	r.byDevice.add(c.deviceID, c)
}

func (r *Relay) removeConnLocked(c *relayConn) {
	if r.conns[c.id] != c {
		return
	}
	delete(r.conns, c.id)
	r.byServer.remove(c.serverID, c)
	r.byDevice.remove(c.deviceID, c)
}

func (r *Relay) serveData(w http.ResponseWriter, req *http.Request) {
	ticket, ok := bearer(req)
	if !ok || !edgeproto.ValidToken(ticket) {
		writeError(w, http.StatusUnauthorized, "data socket needs its ticket")
		return
	}
	r.mu.Lock()
	c := r.conns[req.PathValue("conn_id")]
	var want string
	if c != nil {
		want = c.ticketHash
		c.ticketHash = ""
	}
	r.mu.Unlock()
	if subtle.ConstantTimeCompare([]byte(edgeproto.HashToken(ticket)), []byte(want)) != 1 {
		if want != "" {
			c.cancel(edgeproto.RefusalNotAttached)
		}
		writeError(w, http.StatusForbidden, "ticket refused")
		return
	}
	ws, err := websocket.Accept(w, req, acceptOptions)
	if err != nil {
		c.cancel(edgeproto.RefusalNotAttached)
		return
	}
	server := spliceSide(c, ws)
	c.attached <- server
	<-c.ctx.Done()
	_ = server.Close()
}
