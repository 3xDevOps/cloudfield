package hosttunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/time/rate"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
)

// A host's VMs may hold hostStreams open streams to this machine at once,
// one session's VM runStreams of them, so that one session cannot lock the
// others on its host out, and a session portStreams on one port either
// way, as a local VM may on one forwarded socket. The streams this machine
// opens and a VM's streams to its home count only per port: what one VM
// opens must not cut this machine off a VM, or a VM off its home.
const (
	hostStreams = 256
	runStreams  = 64
	portStreams = 16
)

// dialTimeout bounds the dial of a socket, on either end, a stream
// carries: a socket that does not answer at once fails the stream, and
// the client in the VM tries again.
const dialTimeout = 5 * time.Second

// GuestOpener opens a guest stream on a host's link; *sshd.Server is one.
type GuestOpener interface {
	OpenHostGuest(ctx context.Context, host domain.HostID, extra []byte) (ssh.Channel, error)
}

// ErrNoRoute is a session with no VM on a host, as far as the tunnel
// knows.
var ErrNoRoute = errors.New("hosttunnel: the session has no VM on a host")

// Primary is the primary's end of the tunnel. It knows each session VM
// on a host by its route and holds every stream of it, so that ending the
// route closes them.
type Primary struct {
	refusals *rate.Limiter
	opener   GuestOpener
	home     func(run string) string
	// maxHost, maxRun and maxPort are hostStreams, runStreams and
	// portStreams; tests lower them.
	maxHost, maxRun, maxPort int

	mu     sync.Mutex
	routes map[string]*route
	open   map[domain.HostID]int
}

type route struct {
	run        string
	host       domain.HostID
	generation int64
	ports      map[uint32]string
	streams    map[*stream]struct{}
}

// stream is one open stream; ending it closes what it carries, now or as
// soon as it holds it.
type stream struct {
	route *route
	port  uint32
	// pooled is a stream a VM opened to a port other than its home's,
	// which counts against its session's and its host's caps.
	pooled bool

	mu    sync.Mutex
	ended bool
	held  []io.Closer
}

func (s *stream) hold(c io.Closer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		_ = c.Close()
		return false
	}
	s.held = append(s.held, c)
	return true
}

func (s *stream) end() {
	s.mu.Lock()
	held := s.held
	s.ended = true
	s.mu.Unlock()
	for _, c := range held {
		_ = c.Close()
	}
}

// NewPrimary returns the primary's end, which opens guest streams with
// opener. home names the socket of a session's home unit, which serves
// its VM's remote home on home.Port; nil serves none.
func NewPrimary(opener GuestOpener, home func(run string) string) *Primary {
	return &Primary{refusals: rate.NewLimiter(rate.Every(5*time.Second), 1), opener: opener, home: home, maxHost: hostStreams, maxRun: runStreams, maxPort: portStreams,
		routes: map[string]*route{}, open: map[domain.HostID]int{}}
}

// Route admits the VM of run at generation on host. A stream it opens to
// a port in ports reaches that socket on this machine; ports is what
// planMounts made for the run's spec. Every stream of an earlier route of
// run closes.
func (p *Primary) Route(run string, host domain.HostID, generation int64, ports map[uint32]string) {
	r := &route{run: run, host: host, generation: generation, ports: map[uint32]string{}, streams: map[*stream]struct{}{}}
	for port, path := range ports {
		r.ports[port] = path
	}
	if p.home != nil {
		r.ports[home.Port] = p.home(run)
	}
	p.mu.Lock()
	ended := streamsOf(p.routes[run])
	p.routes[run] = r
	p.mu.Unlock()
	endAll(ended)
}

// End closes every stream of run and forgets its route: when the session
// ends, sleeps saved, or its VM is destroyed.
func (p *Primary) End(run string) {
	p.mu.Lock()
	ended := streamsOf(p.routes[run])
	delete(p.routes, run)
	p.mu.Unlock()
	endAll(ended)
}

// EndHost does End for every session on host: when the host is removed
// or declared lost.
func (p *Primary) EndHost(host domain.HostID) {
	var ended []*stream
	p.mu.Lock()
	for run, r := range p.routes {
		if r.host == host {
			delete(p.routes, run)
			ended = append(ended, streamsOf(r)...)
		}
	}
	p.mu.Unlock()
	endAll(ended)
}

// streamsOf lists r's streams. Called with p.mu held.
func streamsOf(r *route) []*stream {
	if r == nil {
		return nil
	}
	list := make([]*stream, 0, len(r.streams))
	for s := range r.streams {
		list = append(list, s)
	}
	return list
}

func endAll(streams []*stream) {
	for _, s := range streams {
		s.end()
	}
}

// refusal is why a stream is not opened, with the SSH reason a host is
// told.
type refusal struct {
	reason ssh.RejectionReason
	text   string
}

func (r *refusal) Error() string { return r.text }

// reserve counts a new stream on run's route to port against the caps.
// A stream from a host names its host and generation, which must be the
// route's, and a port the route maps.
func (p *Primary) reserve(run string, port uint32, from *Target, host domain.HostID) (*stream, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.routes[run]
	path := ""
	if from != nil {
		if r != nil && r.host == host && r.generation == from.Generation {
			path = r.ports[port]
		}
		if path == "" {
			return nil, "", &refusal{ssh.Prohibited, fmt.Sprintf("no stream to port %d of session %s generation %d from this host", port, run, from.Generation)}
		}
	} else if r == nil {
		return nil, "", fmt.Errorf("%w: %s", ErrNoRoute, run)
	}
	pooled := from != nil && port != home.Port
	if n := p.open[r.host]; pooled && n >= p.maxHost {
		return nil, "", &refusal{ssh.ResourceShortage, fmt.Sprintf("this machine has %d tunnel streams open, the most a host may", n)}
	}
	onPort, inPool := 0, 0
	for s := range r.streams {
		if s.port == port {
			onPort++
		}
		if s.pooled {
			inPool++
		}
	}
	if pooled && inPool >= p.maxRun {
		return nil, "", &refusal{ssh.ResourceShortage, fmt.Sprintf("session %s has %d tunnel streams from its VM open, the most one session may", run, inPool)}
	}
	if onPort >= p.maxPort {
		return nil, "", &refusal{ssh.ResourceShortage, fmt.Sprintf("session %s has %d tunnel streams open on port %d, the most one port may", run, onPort, port)}
	}
	s := &stream{route: r, port: port, pooled: pooled}
	r.streams[s] = struct{}{}
	if s.pooled {
		p.open[r.host]++
	}
	return s, path, nil
}

func (p *Primary) release(s *stream) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := s.route.streams[s]; !ok {
		return
	}
	delete(s.route.streams, s)
	if !s.pooled {
		return
	}
	if p.open[s.route.host]--; p.open[s.route.host] == 0 {
		delete(p.open, s.route.host)
	}
}

// Stream takes a stream a VM on host opened: sshd's Config.HostStreams.
// It dials the socket the route maps the stream's port to and carries the
// bytes until either side closes.
func (p *Primary) Stream(ctx context.Context, host domain.HostID, nc ssh.NewChannel) {
	t, err := parseTarget(nc.ExtraData())
	reject := func(reason ssh.RejectionReason, text string) {
		if p.refusals.Allow() {
			slog.Warn("hosttunnel: refused stream from host", "host", host, "run", t.RunID, "generation", t.Generation, "port", t.Port, "error", text)
		}
		_ = nc.Reject(reason, text)
	}
	if err != nil {
		reject(ssh.Prohibited, err.Error())
		return
	}
	s, path, err := p.reserve(t.RunID, t.Port, &t, host)
	if err != nil {
		var r *refusal
		errors.As(err, &r)
		reject(r.reason, r.text)
		return
	}
	defer p.release(s)
	conn, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "unix", path)
	if err != nil {
		// The host is told why without the socket's path on this machine.
		var op *net.OpError
		if errors.As(err, &op) {
			err = op.Err
		}
		reject(ssh.ConnectionFailed, fmt.Sprintf("dial the socket of port %d: %v", t.Port, err))
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		_ = conn.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	if s.hold(ch) && s.hold(conn) {
		pipe(ctx, ch, conn)
		return
	}
	_ = ch.Close()
	_ = conn.Close()
}

// DialGuest opens a stream to port in the VM of run, on the host its
// route names; the host connects it to the port. Close the connection
// when done: that ends the stream.
func (p *Primary) DialGuest(ctx context.Context, run string, port uint32) (net.Conn, error) {
	s, _, err := p.reserve(run, port, nil, "")
	if err != nil {
		return nil, err
	}
	t := Target{RunID: run, Generation: s.route.generation, Port: port}
	ch, err := p.opener.OpenHostGuest(ctx, s.route.host, t.payload())
	if err != nil {
		p.release(s)
		return nil, fmt.Errorf("hosttunnel: open port %d of session %s: %w", port, run, err)
	}
	a := addr(fmt.Sprintf("%s/%s:%d", s.route.host, run, port))
	conn := chanconn.New(ch, a, a)
	if !s.hold(conn) {
		p.release(s)
		return nil, fmt.Errorf("hosttunnel: port %d of session %s: the session's route ended", port, run)
	}
	go func() {
		<-conn.Done()
		p.release(s)
	}()
	return conn, nil
}

type addr string

func (a addr) Network() string { return "cloudfield-tunnel" }
func (a addr) String() string  { return string(a) }
