package egress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type Network interface {
	EgressGateway(ctx context.Context, create bool) (netip.Addr, error)
	EgressCreationKey(ctx context.Context, ip netip.Addr) (string, error)
}

// SharedNetwork is an egress network other servers' containers may be on
// too: a Docker daemon's. It lists the creation keys of every container on it.
type SharedNetwork interface {
	Network
	EgressCreationKeys(ctx context.Context) ([]string, error)
}

type Store interface {
	GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error)
	GetWorkspace(ctx context.Context, id domain.WorkspaceID) (*domain.Workspace, error)
}

type Publisher interface {
	Publish(ctx context.Context, e events.Event) (events.Event, error)
}

// maxReportedHosts bounds the denials one run adds to its timeline, so an
// agent that tries many hosts cannot flood it.
const maxReportedHosts = 20

// maxReportedRuns bounds the runs whose reported hosts the proxy remembers.
// Past it the proxy forgets them all, so a run may note a host twice.
const maxReportedRuns = 1024

// recheckInterval is how soon an open tunnel closes after an admin removes
// its host from the list.
const recheckInterval = 10 * time.Second

const dialTimeout = 30 * time.Second

// refusalTimeout bounds writing a refusal to a client that reads nothing.
const refusalTimeout = 10 * time.Second

// fallbackDelay is how long an address that has not answered, such as an IPv6
// one the server has no working route to, holds up the next address.
const fallbackDelay = 300 * time.Millisecond

var (
	// sharedAddressSpace (RFC 6598) holds tailnet addresses and Alibaba
	// Cloud's metadata service.
	sharedAddressSpace = netip.MustParsePrefix("100.64.0.0/10")
	thisNetwork        = netip.MustParsePrefix("0.0.0.0/8")

	errUnknownSource = errors.New("not a session with egress control on")
)

type addrsKey struct{}

// Proxy reads the host list on every request, so a change applies to
// running runs at once.
type Proxy struct {
	network   Network
	shared    SharedNetwork
	store     Store
	bus       Publisher
	forwarder *httputil.ReverseProxy
	lookup    func(ctx context.Context, host string) (resolved, reachable []netip.Addr, err error)
	// resolve looks a name up for the Assistant's proxy.
	resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// dial is dialChecked; tests reach an upstream on another port.
	dial func(ctx context.Context, network, address string) (net.Conn, error)
	// assistantConns caps each Assistant listener's open connections.
	assistantConns int
	// assistantLookup bounds one name lookup of the Assistant's proxy.
	assistantLookup time.Duration
	recheck         time.Duration
	// port is Port; tests listen on an ephemeral one instead.
	port uint16

	mu                sync.Mutex
	server            *http.Server
	addr              netip.AddrPort
	reported          map[domain.RunID]map[string]bool
	assistantReported map[domain.MemberID]*assistantRefusals
	blocked           []netip.Addr
	// upstreams is every connection open made that is not yet closed.
	upstreams map[*upstreamConn]struct{}
	carry     Carry
}

func New(network Network, store Store, bus Publisher) *Proxy {
	p := &Proxy{
		network: network,
		store:   store,
		bus:     bus,
		lookup:  lookup,
		resolve: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		},
		dial:              dialChecked,
		assistantConns:    assistantConns,
		assistantLookup:   assistantLookupTimeout,
		recheck:           recheckInterval,
		port:              Port,
		reported:          map[domain.RunID]map[string]bool{},
		assistantReported: map[domain.MemberID]*assistantRefusals{},
		upstreams:         map[*upstreamConn]struct{}{},
	}
	p.forwarder = &httputil.ReverseProxy{
		Rewrite: func(*httputil.ProxyRequest) {},
		Transport: &http.Transport{
			DialContext:       p.open,
			DisableKeepAlives: true,
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, fmt.Sprintf("cloudfield: forward to %s: %v", r.URL.Host, err), http.StatusBadGateway)
		},
	}
	return p
}

func (p *Proxy) Prepare(ctx context.Context) (map[string]string, error) {
	gateway, err := p.network.EgressGateway(ctx, true)
	if err != nil {
		return nil, err
	}
	addr, err := p.listen(gateway)
	if err != nil {
		return nil, err
	}
	return Env(addr), nil
}

// NewShared is New for a SharedNetwork: Resume binds only when one of the
// network's containers is a run in store, so a server with none leaves the
// address to the server whose runs need it.
func NewShared(network SharedNetwork, store Store, bus Publisher) *Proxy {
	p := New(network, store, bus)
	p.shared = network
	return p
}

// Resume serves the runs that kept their containers across a server restart.
// Without an egress network there are none.
func (p *Proxy) Resume(ctx context.Context) error {
	gateway, err := p.network.EgressGateway(ctx, false)
	if errors.Is(err, runtime.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if p.shared != nil {
		var keys []string
		if keys, err = p.shared.EgressCreationKeys(ctx); err != nil {
			return err
		}
		own := false
		for _, key := range keys {
			if _, err = p.store.GetRun(ctx, domain.RunID(key)); err == nil {
				own = true
				break
			}
			if !errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("look up session %s: %w", key, err)
			}
		}
		if !own {
			return nil
		}
	}
	_, err = p.listen(gateway)
	return err
}

func (p *Proxy) listen(gateway netip.Addr) (netip.AddrPort, error) {
	addr := netip.AddrPortFrom(gateway, p.port)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.server != nil && p.addr == addr {
		return addr, nil
	}
	ln, err := net.Listen("tcp", addr.String())
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("egress: listen on %s: %w", addr, err)
	}
	if p.server != nil {
		// The network was recreated on another subnet, which only happens
		// once every container on the old one is gone.
		_ = p.server.Close()
	}
	server := &http.Server{
		Handler:           http.HandlerFunc(p.serve),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       time.Minute,
	}
	p.server, p.addr = server, addr
	go func() {
		if serveErr := server.Serve(ln); !errors.Is(serveErr, http.ErrServerClosed) {
			slog.Error("egress: proxy stopped", "addr", addr, "error", serveErr)
		}
	}()
	return addr, nil
}

// Block makes the proxy refuse addrs as it refuses this server's own: on a
// host, the primary's, which its VMs must not reach. It closes the
// connections the proxy holds to them, and one still opening is closed
// before it carries anything.
func (p *Proxy) Block(addrs []netip.Addr) {
	blocked := make([]netip.Addr, len(addrs))
	for i, a := range addrs {
		blocked[i] = a.Unmap()
	}
	p.mu.Lock()
	p.blocked = blocked
	var refused []*upstreamConn
	for c := range p.upstreams {
		if slices.Contains(blocked, c.addr) {
			refused = append(refused, c)
		}
	}
	p.mu.Unlock()
	for _, c := range refused {
		_ = c.Close()
	}
}

// upstreamConn is a connection the proxy opened, at the address it reached.
type upstreamConn struct {
	net.Conn
	p    *Proxy
	addr netip.Addr
}

func (c *upstreamConn) Close() error {
	c.p.mu.Lock()
	delete(c.p.upstreams, c)
	c.p.mu.Unlock()
	return c.Conn.Close()
}

func (c *upstreamConn) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return nil
}

// ReadFrom and WriteTo keep the copy the kernel does between two TCP
// connections, which io.Copy finds only on the connection itself.
func (c *upstreamConn) ReadFrom(r io.Reader) (int64, error) { return io.Copy(c.Conn, r) }

func (c *upstreamConn) WriteTo(w io.Writer) (int64, error) { return io.Copy(w, c.Conn) }

// open dials address and keeps the connection for Block to close. Block
// names an address either before the connection is kept, which is then
// refused, or after, and closes it.
func (p *Proxy) open(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := p.dial(ctx, network, address)
	if err != nil {
		return nil, err
	}
	c := &upstreamConn{Conn: conn, p: p}
	if tcp, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
		c.addr = tcp.AddrPort().Addr().Unmap()
	}
	p.mu.Lock()
	refused := slices.Contains(p.blocked, c.addr)
	if !refused {
		p.upstreams[c] = struct{}{}
	}
	p.mu.Unlock()
	if refused {
		_ = conn.Close()
		return nil, fmt.Errorf("the proxy no longer connects to %s", c.addr)
	}
	return c, nil
}

func (p *Proxy) unblocked(addrs []netip.Addr) []netip.Addr {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.blocked) == 0 {
		return addrs
	}
	return slices.DeleteFunc(slices.Clone(addrs), func(a netip.Addr) bool { return slices.Contains(p.blocked, a.Unmap()) })
}

func (p *Proxy) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.server == nil {
		return nil
	}
	return p.server.Close()
}

func (p *Proxy) serve(w http.ResponseWriter, r *http.Request) {
	if (r.Method != http.MethodConnect && r.URL.Scheme != "http") || r.URL.Host == "" {
		refuse(w, r, http.StatusBadRequest, "cloudfield: the egress proxy takes CONNECT and absolute http:// URLs")
		return
	}
	host := strings.TrimSuffix(strings.ToLower(r.URL.Hostname()), ".")
	port := r.URL.Port()
	if port == "" {
		port = "80"
		if r.Method == http.MethodConnect {
			port = "443"
		}
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		refuse(w, r, http.StatusBadRequest, fmt.Sprintf("cloudfield: %q is not a port", port))
		return
	}
	// A client that half-closes after its CONNECT cancels r.Context(); it
	// still gets an answer.
	ctx := context.WithoutCancel(r.Context())
	run, ws, err := p.source(ctx, r.RemoteAddr)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, errUnknownSource) {
			status = http.StatusForbidden
		}
		refuse(w, r, status, "cloudfield: "+err.Error())
		return
	}
	conf, confined, err := p.confinement(ctx, run.ID)
	if err != nil {
		refuse(w, r, http.StatusBadGateway, "cloudfield: read whether the session is carried: "+err.Error())
		return
	}
	if c := p.carried(); c != nil && host == ReservedGitHost {
		if r.Method == http.MethodConnect {
			refuse(w, r, http.StatusForbidden, "cloudfield: the carried endpoint serves only git fetch and push")
			return
		}
		c.ServeGit(w, r, run, ws)
		return
	}
	if confined && allowed(conf.Forge, host) {
		p.deny(w, r, run, host, carriedLine(host))
		return
	}
	if !allowed(runHosts(run, ws), host) {
		msg := fmt.Sprintf("cloudfield: egress to %s denied; allow it with cloudfield workspace env egress allow --workspace %s %s", host, ws.ID, host)
		if run.Permission == domain.PermissionIsolated {
			msg = fmt.Sprintf("cloudfield: egress to %s denied; an isolated session reaches only the agents' own hosts", host)
		}
		p.deny(w, r, run, host, msg)
		return
	}
	resolved, addrs, err := p.lookup(ctx, host)
	if err != nil {
		refuse(w, r, http.StatusBadGateway, "cloudfield: "+err.Error())
		return
	}
	if kept := p.unblocked(addrs); len(kept) < len(addrs) {
		if len(kept) == 0 {
			p.deny(w, r, run, host, fmt.Sprintf("cloudfield: egress to %s denied: it resolves to %s, and the proxy never connects to the primary this machine runs sessions for", host, joinAddrs(resolved)))
			return
		}
		addrs = kept
	}
	if len(addrs) == 0 {
		p.deny(w, r, run, host, fmt.Sprintf("cloudfield: egress to %s denied: it resolves to %s, and the proxy never connects to loopback, private, link-local or this server's addresses", host, joinAddrs(resolved)))
		return
	}
	if confined {
		shared, shareErr := p.sharesForgeAddr(ctx, conf, resolved)
		if shareErr != nil {
			refuse(w, r, http.StatusBadGateway, "cloudfield: "+shareErr.Error())
			return
		}
		if shared {
			p.deny(w, r, run, host, carriedLine(host))
			return
		}
	}
	if r.Method == http.MethodConnect {
		var check func(io.Reader) ([]byte, error)
		if confined {
			check = func(client io.Reader) ([]byte, error) {
				hello, helloErr := checkSNI(client, host)
				if helloErr != nil {
					p.note(ctx, run, host, helloErr.Error())
					return nil, helloErr
				}
				return hello, nil
			}
		}
		p.tunnel(w, r.WithContext(context.WithValue(ctx, addrsKey{}, addrs)), port, check, func(done <-chan struct{}, end func()) {
			p.closeWhenDenied(done, run, host, end, confined)
		})
		return
	}
	// A forwarded request still ends when its client goes away.
	forward, cancel := context.WithCancel(context.WithValue(r.Context(), addrsKey{}, addrs))
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go p.closeWhenDenied(done, run, host, cancel, confined)
	p.forwarder.ServeHTTP(w, r.WithContext(forward))
}

func (p *Proxy) source(ctx context.Context, remote string) (*domain.Run, *domain.Workspace, error) {
	addr, err := netip.ParseAddrPort(remote)
	if err != nil {
		return nil, nil, fmt.Errorf("parse the source address %q: %w", remote, err)
	}
	ip := addr.Addr().Unmap()
	key, err := p.network.EgressCreationKey(ctx, ip)
	if errors.Is(err, runtime.ErrNotFound) {
		return nil, nil, fmt.Errorf("%s is %w", ip, errUnknownSource)
	}
	if err != nil {
		return nil, nil, err
	}
	// The scheduler creates a run's container with the run ID as its
	// creation key.
	run, err := p.store.GetRun(ctx, domain.RunID(key))
	if err != nil {
		return nil, nil, fmt.Errorf("look up session %s: %w", key, err)
	}
	ws, err := p.store.GetWorkspace(ctx, run.WorkspaceID)
	if err != nil {
		return nil, nil, fmt.Errorf("look up workspace %s: %w", run.WorkspaceID, err)
	}
	return run, ws, nil
}

func (p *Proxy) deny(w http.ResponseWriter, r *http.Request, run *domain.Run, host, msg string) {
	p.note(r.Context(), run, host, msg)
	refuse(w, r, http.StatusForbidden, msg)
}

// note adds msg to run's timeline the first time host is denied.
func (p *Proxy) note(ctx context.Context, run *domain.Run, host, msg string) {
	p.mu.Lock()
	hosts := p.reported[run.ID]
	if hosts == nil {
		if len(p.reported) >= maxReportedRuns {
			clear(p.reported)
		}
		hosts = map[string]bool{}
		p.reported[run.ID] = hosts
	}
	first := !hosts[host] && len(hosts) < maxReportedHosts
	if first {
		hosts[host] = true
	}
	p.mu.Unlock()
	if first {
		if _, err := p.bus.Publish(context.WithoutCancel(ctx), events.Event{
			WorkspaceID: run.WorkspaceID,
			RunID:       run.ID,
			Payload:     events.TimelinePayload{Kind: events.TimelineNote, Message: msg, AgentNamed: true},
		}); err != nil {
			slog.Warn("egress: record a denial on the run timeline", "run", run.ID, "host", host, "error", err)
		}
	}
}

// answerTimeout bounds writing a tunnel's 200 answer.
const answerTimeout = 10 * time.Second

// tunnel connects to the request's host at port, answers 200 and pipes both
// ways. With check, the client's first bytes are read and checked before
// the upstream is dialled, and check returns them to send on; an error from
// it closes the tunnel. watch runs beside the pipe until done and may end
// it.
func (p *Proxy) tunnel(w http.ResponseWriter, r *http.Request, port string, check func(io.Reader) ([]byte, error), watch func(done <-chan struct{}, end func())) {
	target := net.JoinHostPort(r.URL.Hostname(), port)
	var mu sync.Mutex
	var upstream net.Conn
	if check == nil {
		dialled, err := p.open(r.Context(), "tcp", target)
		if err != nil {
			refuse(w, r, http.StatusBadGateway, fmt.Sprintf("cloudfield: connect to %s: %v", r.URL.Host, err))
			return
		}
		upstream = dialled
	}
	closeUpstream := func() {
		mu.Lock()
		defer mu.Unlock()
		if upstream != nil {
			_ = upstream.Close()
		}
	}
	defer closeUpstream()
	conn, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "cloudfield: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer func() { _ = conn.Close() }()
	closeBoth := func() {
		closeUpstream()
		_ = conn.Close()
	}
	done := make(chan struct{})
	defer close(done)
	go watch(done, closeBoth)
	if conn.SetDeadline(time.Now().Add(answerTimeout)) != nil {
		return
	}
	if _, err = io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	if conn.SetDeadline(time.Time{}) != nil {
		return
	}
	if check != nil {
		if conn.SetReadDeadline(time.Now().Add(helloTimeout)) != nil {
			return
		}
		first, checkErr := check(buffered.Reader)
		if checkErr != nil || conn.SetReadDeadline(time.Time{}) != nil {
			return
		}
		dialled, err := p.open(r.Context(), "tcp", target)
		if err != nil {
			slog.Warn("egress: connect a checked tunnel", "target", target, "error", err)
			return
		}
		mu.Lock()
		upstream = dialled
		mu.Unlock()
		// A watch that ended the tunnel while it dialled ends it here.
		if r.Context().Err() != nil {
			return
		}
		if _, err = dialled.Write(first); err != nil {
			return
		}
	}
	go func() {
		_, copyErr := io.Copy(upstream, buffered.Reader)
		if copyErr == nil {
			if half, ok := upstream.(interface{ CloseWrite() error }); ok {
				copyErr = half.CloseWrite()
			}
		}
		if copyErr != nil {
			closeBoth()
		}
	}()
	_, _ = io.Copy(conn, upstream)
}

// closeWhenDenied ends a connection once its host leaves the run's list, or
// joins a confined run's forge set, or once either cannot be read.
func (p *Proxy) closeWhenDenied(done <-chan struct{}, run *domain.Run, host string, end func(), confined bool) {
	ticker := time.NewTicker(p.recheck)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			ws, err := p.store.GetWorkspace(context.Background(), run.WorkspaceID)
			if err != nil || !allowed(runHosts(run, ws), host) {
				end()
				return
			}
			if confined {
				c, ok, carryErr := p.confinement(context.Background(), run.ID)
				if carryErr != nil || ok && allowed(c.Forge, host) {
					end()
					return
				}
			}
		}
	}
}

// dialChecked connects only to the addresses serve resolved and checked for
// this request, so a name cannot resolve again to a different address.
func dialChecked(ctx context.Context, network, address string) (net.Conn, error) {
	addrs, _ := ctx.Value(addrsKey{}).([]netip.Addr)
	_, port, splitErr := net.SplitHostPort(address)
	if splitErr != nil {
		return nil, splitErr
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("no checked address for %s", address)
	}
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	type attempt struct {
		conn net.Conn
		err  error
	}
	attempts := make(chan attempt, len(addrs))
	for i, addr := range addrs {
		go func() {
			select {
			case <-time.After(time.Duration(i) * fallbackDelay):
			case <-ctx.Done():
				attempts <- attempt{err: ctx.Err()}
				return
			}
			var dialer net.Dialer
			c, err := dialer.DialContext(ctx, network, net.JoinHostPort(addr.String(), port))
			attempts <- attempt{c, err}
		}()
	}
	var conn net.Conn
	var errs []error
	for range addrs {
		a := <-attempts
		switch {
		case a.err != nil:
			errs = append(errs, a.err)
		case conn == nil:
			conn = a.conn
			cancel()
		default:
			_ = a.conn.Close()
		}
	}
	if conn != nil {
		return conn, nil
	}
	return nil, errors.Join(errs...)
}

// refuse puts msg in the status line of a refused CONNECT as well, because
// many clients show only that line when a tunnel fails.
func refuse(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if r.Method != http.MethodConnect {
		http.Error(w, msg, status)
		return
	}
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, msg, status)
		return
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetWriteDeadline(time.Now().Add(refusalTimeout))
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s\n", status, msg, len(msg)+1, msg)
}

func lookup(ctx context.Context, host string) (resolved, reachable []netip.Addr, err error) {
	if resolved, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host); err != nil {
		return nil, nil, fmt.Errorf("resolve %s: %w", host, err)
	}
	reachable, err = publicAddrs(resolved)
	return resolved, reachable, err
}

// publicAddrs drops the addresses an allowed name must not lead to: this
// server, its LANs and tailnets, and cloud metadata services.
func publicAddrs(addrs []netip.Addr) ([]netip.Addr, error) {
	own, err := net.InterfaceAddrs()
	if err != nil {
		return nil, fmt.Errorf("list this server's addresses: %w", err)
	}
	local := make(map[netip.Addr]bool, len(own))
	for _, a := range own {
		if prefix, parseErr := netip.ParsePrefix(a.String()); parseErr == nil {
			local[prefix.Addr().Unmap()] = true
		}
	}
	var public []netip.Addr
	for _, addr := range addrs {
		addr = addr.Unmap()
		if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsMulticast() || addr.IsUnspecified() ||
			sharedAddressSpace.Contains(addr) || thisNetwork.Contains(addr) || local[addr] {
			continue
		}
		public = append(public, addr)
	}
	return public, nil
}

func joinAddrs(addrs []netip.Addr) string {
	s := make([]string, len(addrs))
	for i, a := range addrs {
		s[i] = a.Unmap().String()
	}
	return strings.Join(s, ", ")
}
