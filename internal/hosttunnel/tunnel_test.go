package hosttunnel

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linktest"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
)

var _ hostlink.Tunnel = (*Host)(nil)

const host domain.HostID = "host-a"

// closedBound is how soon a stream must close after what ends it; the
// contract allows 5 s.
const closedBound = 5 * time.Second

func signer(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// shortDir is a directory whose socket paths fit a sun_path.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "tun")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// serve answers every connection on a new unix socket at path with
// handle, until the test ends.
func serve(t *testing.T, path string, handle func(net.Conn)) {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handle(c)
		}
	}()
}

// echo answers each line with name, a colon and the line.
func echo(name string) func(net.Conn) {
	return func(c net.Conn) {
		defer c.Close() //nolint:errcheck // test
		r := bufio.NewReader(c)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if _, err = fmt.Fprintf(c, "%s:%s", name, line); err != nil {
				return
			}
		}
	}
}

// fakeVM is a VM's vsock device: it takes CONNECT <port> and echoes as
// that port.
func fakeVM(c net.Conn) {
	r := bufio.NewReader(c)
	line, err := r.ReadString('\n')
	port, ok := strings.CutPrefix(strings.TrimSpace(line), "CONNECT ")
	if err != nil || !ok {
		_ = c.Close()
		return
	}
	_, _ = io.WriteString(c, "OK 1073741824\n")
	echo("vm" + port)(bufConn{c, r})
}

// bufConn reads what its reader buffered before the rest of Conn.
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (b bufConn) Read(p []byte) (int, error) { return b.r.Read(p) }

type vms struct {
	vsock      string
	generation int64
}

func (v vms) Vsock(run string, generation int64) (string, error) {
	if run != "run-a" || generation != v.generation {
		return "", fmt.Errorf("no VM of session %s at generation %d", run, generation)
	}
	return v.vsock, nil
}

// link is a primary and a host joined by one SSH connection through a
// proxy the test can cut.
type link struct {
	primary *Primary
	host    *Host
	proxy   *linktest.Proxy
	dir     string

	mu    sync.Mutex
	sconn *ssh.ServerConn
	conns int
}

func (l *link) OpenHostGuest(ctx context.Context, id domain.HostID, extra []byte) (ssh.Channel, error) {
	if id != host {
		return nil, fmt.Errorf("no host %s", id)
	}
	l.mu.Lock()
	c := l.sconn
	l.mu.Unlock()
	ch, reqs, err := c.OpenChannel(hostproto.ChannelGuest, extra)
	if err != nil {
		return nil, err
	}
	go ssh.DiscardRequests(reqs)
	return ch, nil
}

func newLink(t *testing.T) *link {
	t.Helper()
	dir := shortDir(t)
	serve(t, filepath.Join(dir, "vsock.sock"), fakeVM)
	l := &link{host: NewHost(vms{vsock: filepath.Join(dir, "vsock.sock"), generation: 1}), dir: dir}
	l.primary = NewPrimary(l, func(run string) string { return filepath.Join(dir, run+"-home.sock") })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer(t))
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				sconn, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				l.mu.Lock()
				l.sconn, l.conns = sconn, l.conns+1
				l.mu.Unlock()
				go ssh.DiscardRequests(reqs)
				// As sshd's, the context ends with the connection.
				ctx, cancel := context.WithCancel(context.Background())
				go func() {
					_ = sconn.Wait()
					cancel()
				}()
				for nc := range chans {
					go l.primary.Stream(ctx, host, nc)
				}
			}()
		}
	}()
	l.proxy = linktest.New(t, ln.Addr().String())
	l.connect(t)
	return l
}

// connect links the host, as hostlink does after Hello.
func (l *link) connect(t *testing.T) {
	t.Helper()
	l.mu.Lock()
	before := l.conns
	l.mu.Unlock()
	client, err := ssh.Dial("tcp", l.proxy.Addr(), &ssh.ClientConfig{User: "host", HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		_ = client.Wait()
		cancel()
	}()
	guests := client.HandleChannelOpen(hostproto.ChannelGuest)
	go func() {
		for nc := range guests {
			go l.host.Guest(ctx, nc)
		}
	}()
	l.host.Linked(ctx, func(extra []byte) (ssh.Channel, error) {
		ch, reqs, err := client.OpenChannel(hostproto.ChannelStream, extra)
		if err != nil {
			return nil, err
		}
		go ssh.DiscardRequests(reqs)
		return ch, nil
	})
	for deadline := time.Now().Add(closedBound); ; time.Sleep(5 * time.Millisecond) {
		l.mu.Lock()
		n := l.conns
		l.mu.Unlock()
		if n > before {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the primary never took the host's connection")
		}
	}
}

// say writes a line on c and returns the answer, or the error.
func say(c net.Conn, line string) (string, error) {
	type answer struct {
		line string
		err  error
	}
	done := make(chan answer, 1)
	go func() {
		if _, err := fmt.Fprintf(c, "%s\n", line); err != nil {
			done <- answer{"", err}
			return
		}
		got, err := bufio.NewReader(c).ReadString('\n')
		done <- answer{strings.TrimSuffix(got, "\n"), err}
	}()
	select {
	case a := <-done:
		return a.line, a.err
	case <-time.After(closedBound):
		// Deadlines do nothing on a guest stream: closing it ends the read.
		_ = c.Close()
		return "", fmt.Errorf("no answer within %s", closedBound)
	}
}

// closedWithin waits for c to read as closed.
func closedWithin(t *testing.T, what string, c net.Conn, bound time.Duration) {
	t.Helper()
	start := time.Now()
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, c)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(bound):
		_ = c.Close()
		t.Fatalf("%s: still open after %s", what, bound)
	}
	if took := time.Since(start); took > bound {
		t.Fatalf("%s: closed after %s; want within %s", what, took, bound)
	}
}

// The primary opens a stream to a port in the VM and the host connects it
// there itself; a port the primary may not open, or a VM at another
// generation, is refused with its reason.
func TestGuestStream(t *testing.T) {
	t.Parallel()
	l := newLink(t)
	ctx := context.Background()
	if _, err := l.primary.DialGuest(ctx, "run-a", guest.APIPort); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("guest stream with no route = %v", err)
	}
	l.primary.Route("run-a", host, 1, nil)
	conn, err := l.primary.DialGuest(ctx, "run-a", guest.APIPort)
	if err != nil {
		t.Fatal(err)
	}
	if got, serr := say(conn, "ping"); serr != nil || got != "vm1024:ping" {
		t.Fatalf("guest stream answered %q, %v", got, serr)
	}
	_ = conn.Close()
	if _, err = l.primary.DialGuest(ctx, "run-a", 1025); err == nil || !strings.Contains(err.Error(), "port 1025 is not one the primary may open") {
		t.Fatalf("guest stream to a forwarded port = %v", err)
	}
	l.primary.Route("run-a", host, 2, nil)
	if _, err = l.primary.DialGuest(ctx, "run-a", guest.GitPort); err == nil || !strings.Contains(err.Error(), "no VM of session run-a at generation 2") {
		t.Fatalf("guest stream to a VM at another generation = %v", err)
	}
}

// A VM's connection to a forwarded port reaches the socket the primary
// mapped it to, and its home port the run's home socket; a port the map
// does not hold, a VM at another generation, or a socket that does not
// answer, closes at once.
func TestHostStream(t *testing.T) {
	t.Parallel()
	l := newLink(t)
	sock := filepath.Join(l.dir, "agent.sock")
	serve(t, sock, echo("agent"))
	l.primary.Route("run-a", host, 1, map[uint32]string{1025: sock})
	vmSide := func(port uint32) string { return filepath.Join(l.dir, "vsock.sock_"+strconv.Itoa(int(port))) }
	lns, err := l.host.Listen("run-a", 1, map[uint32]string{1025: vmSide(1025), 1026: vmSide(1026), home.Port: vmSide(home.Port)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lns.Close() })
	dial := func(port uint32) net.Conn {
		c, derr := net.Dial("unix", vmSide(port))
		if derr != nil {
			t.Fatal(derr)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	if got, serr := say(dial(1025), "hello"); serr != nil || got != "agent:hello" {
		t.Fatalf("stream to a forwarded socket answered %q, %v", got, serr)
	}
	closedWithin(t, "a port the map does not hold", dial(1026), time.Second)
	closedWithin(t, "a home socket that is not there", dial(home.Port), time.Second)
	serve(t, filepath.Join(l.dir, "run-a-home.sock"), echo("home"))
	if got, serr := say(dial(home.Port), "ls"); serr != nil || got != "home:ls" {
		t.Fatalf("stream to the home answered %q, %v", got, serr)
	}
	answer := filepath.Join(l.dir, "answer.sock")
	serve(t, answer, func(c net.Conn) {
		defer c.Close() //nolint:errcheck // test
		got, _ := io.ReadAll(c)
		_, _ = fmt.Fprintf(c, "got:%s", got)
	})
	l.primary.Route("run-a", host, 1, map[uint32]string{1025: answer})
	half := dial(1025).(*net.UnixConn)
	if _, err = io.WriteString(half, "request"); err != nil {
		t.Fatal(err)
	}
	if err = half.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	reply := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(half)
		reply <- string(b)
	}()
	select {
	case got := <-reply:
		if got != "got:request" {
			t.Fatalf("a client that half-closed got %q", got)
		}
	case <-time.After(closedBound):
		t.Fatal("a client that half-closed got no reply")
	}
	l.primary.Route("run-b", "host-b", 1, map[uint32]string{1025: sock})
	other, err := l.host.Listen("run-b", 1, map[uint32]string{1025: filepath.Join(l.dir, "other.sock")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	c, err := net.Dial("unix", filepath.Join(l.dir, "other.sock"))
	if err != nil {
		t.Fatal(err)
	}
	closedWithin(t, "a stream for a session on another host", c, time.Second)
	stale, err := l.host.Listen("run-a", 2, map[uint32]string{1025: filepath.Join(l.dir, "stale.sock")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stale.Close() })
	c, err = net.Dial("unix", filepath.Join(l.dir, "stale.sock"))
	if err != nil {
		t.Fatal(err)
	}
	closedWithin(t, "a stream at another generation", c, time.Second)
}

// Streams over the caps are refused with the reason, and one that closes
// makes room. The streams the VMs open never lock the primary out of a
// VM.
func TestStreamCaps(t *testing.T) {
	t.Parallel()
	l := newLink(t)
	l.primary.maxPort, l.primary.maxHost = 2, 3
	ctx := context.Background()
	sockets := map[uint32]string{}
	vmSide := map[uint32]string{}
	for _, port := range []uint32{1025, 1026} {
		sockets[port] = filepath.Join(l.dir, fmt.Sprintf("s%d.sock", port))
		serve(t, sockets[port], echo("agent"))
		vmSide[port] = filepath.Join(l.dir, fmt.Sprintf("vsock.sock_%d", port))
	}
	l.primary.Route("run-a", host, 1, sockets)
	lns, err := l.host.Listen("run-a", 1, vmSide)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lns.Close() })
	hostStream := func(port uint32) (net.Conn, error) {
		c, derr := net.Dial("unix", vmSide[port])
		if derr != nil {
			t.Fatal(derr)
		}
		t.Cleanup(func() { _ = c.Close() })
		if got, serr := say(c, "x"); serr != nil || got != "agent:x" {
			return nil, fmt.Errorf("host stream answered %q, %v", got, serr)
		}
		return c, nil
	}

	var held []net.Conn
	hold := func(port uint32) {
		c, herr := hostStream(port)
		if herr != nil {
			t.Fatal(herr)
		}
		held = append(held, c)
	}
	hold(1025)
	hold(1025)
	if _, err = hostStream(1025); err == nil {
		t.Fatal("a third stream on one port was carried")
	}
	hold(1026)
	if _, err = hostStream(1026); err == nil {
		t.Fatal("a fourth stream from the host was carried")
	}
	for range 2 {
		g, gerr := l.primary.DialGuest(ctx, "run-a", guest.APIPort)
		if gerr != nil {
			t.Fatalf("guest stream while the host's VMs fill their cap = %v", gerr)
		}
		t.Cleanup(func() { _ = g.Close() })
	}
	if _, err = l.primary.DialGuest(ctx, "run-a", guest.APIPort); err == nil || !strings.Contains(err.Error(), "has 2 tunnel streams open on port 1024, the most one port may") {
		t.Fatalf("third guest stream on one port = %v", err)
	}

	_ = held[2].Close()
	for deadline := time.Now().Add(closedBound); ; time.Sleep(10 * time.Millisecond) {
		c, herr := hostStream(1026)
		if herr == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no room after a stream closed: %v", herr)
		}
	}
	for _, c := range held[:2] {
		_ = c.Close()
	}
	for deadline := time.Now().Add(closedBound); ; time.Sleep(10 * time.Millisecond) {
		l.primary.mu.Lock()
		n := l.primary.open[host]
		l.primary.mu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d streams still counted after every one closed", n)
		}
	}
}

// Ending a session's route closes its streams both ways at once; a cut
// link closes them too, and nothing waits on it.
func TestStreamsCloseWithTheirRunAndLink(t *testing.T) {
	t.Parallel()
	l := newLink(t)
	sock := filepath.Join(l.dir, "agent.sock")
	serve(t, sock, echo("agent"))
	l.primary.Route("run-a", host, 1, map[uint32]string{1025: sock})
	vmSide := filepath.Join(l.dir, "vsock.sock_1025")
	lns, err := l.host.Listen("run-a", 1, map[uint32]string{1025: vmSide})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lns.Close() })
	ctx := context.Background()
	open := func() (net.Conn, net.Conn) {
		g, gerr := l.primary.DialGuest(ctx, "run-a", guest.APIPort)
		if gerr != nil {
			t.Fatal(gerr)
		}
		if got, serr := say(g, "a"); serr != nil || got != "vm1024:a" {
			t.Fatalf("guest stream answered %q, %v", got, serr)
		}
		h, herr := net.Dial("unix", vmSide)
		if herr != nil {
			t.Fatal(herr)
		}
		if got, serr := say(h, "b"); serr != nil || got != "agent:b" {
			t.Fatalf("host stream answered %q, %v", got, serr)
		}
		return g, h
	}

	g, h := open()
	l.primary.End("run-a")
	closedWithin(t, "guest stream after the run ended", g, time.Second)
	closedWithin(t, "host stream after the run ended", h, time.Second)
	if _, err = l.primary.DialGuest(ctx, "run-a", guest.APIPort); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("guest stream after the run ended = %v", err)
	}

	l.primary.Route("run-a", host, 1, map[uint32]string{1025: sock})
	g, h = open()
	l.proxy.Cut()
	closedWithin(t, "guest stream after the link was cut", g, closedBound)
	closedWithin(t, "host stream after the link was cut", h, closedBound)
	c, err := net.Dial("unix", vmSide)
	if err != nil {
		t.Fatal(err)
	}
	closedWithin(t, "a stream while the host has no link", c, time.Second)

	l.connect(t)
	g, h = open()
	l.primary.EndHost(host)
	closedWithin(t, "guest stream after its host ended", g, time.Second)
	closedWithin(t, "host stream after its host ended", h, time.Second)
}

// One session's VM cannot take a host's every stream: it stops at its own
// cap, and another session on the host still opens streams and, past the
// host's cap, its home.
func TestOneSessionCannotStarveAnother(t *testing.T) {
	t.Parallel()
	l := newLink(t)
	l.primary.maxHost, l.primary.maxRun, l.primary.maxPort = 3, 2, 2
	vmSide := map[string]map[uint32]string{}
	for _, run := range []string{"run-a", "run-b"} {
		sockets := map[uint32]string{}
		vmSide[run] = map[uint32]string{home.Port: filepath.Join(l.dir, run+"-vm-home.sock")}
		for _, port := range []uint32{1025, 1026, 1027} {
			sockets[port] = filepath.Join(l.dir, fmt.Sprintf("%s-%d.sock", run, port))
			serve(t, sockets[port], echo("agent"))
			vmSide[run][port] = filepath.Join(l.dir, fmt.Sprintf("%s-vm-%d.sock", run, port))
		}
		serve(t, filepath.Join(l.dir, run+"-home.sock"), echo("home"))
		l.primary.Route(run, host, 1, sockets)
		lns, err := l.host.Listen(run, 1, vmSide[run])
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lns.Close() })
	}
	stream := func(run string, port uint32) error {
		c, err := net.Dial("unix", vmSide[run][port])
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		want := "agent:x"
		if port == home.Port {
			want = "home:x"
		}
		if got, serr := say(c, "x"); serr != nil || got != want {
			return fmt.Errorf("session %s port %d answered %q, %v", run, port, got, serr)
		}
		return nil
	}
	for _, port := range []uint32{1025, 1026} {
		if err := stream("run-a", port); err != nil {
			t.Fatal(err)
		}
	}
	if err := stream("run-a", 1027); err == nil {
		t.Fatal("a session's VM opened more streams than one session may")
	}
	if err := stream("run-b", 1025); err != nil {
		t.Fatalf("another session's stream while the first is at its cap: %v", err)
	}
	if err := stream("run-b", 1026); err == nil {
		t.Fatal("a stream past the host's cap was carried")
	}
	for range 2 {
		if err := stream("run-b", home.Port); err != nil {
			t.Fatalf("a home stream while the host is at its cap: %v", err)
		}
	}
}

// A cut link closes a stream whose socket stopped reading on either end,
// and gives back its place under the host's cap.
func TestStalledStreamsCloseWhenTheLinkIsCut(t *testing.T) {
	t.Parallel()
	l := newLink(t)
	stalled := make(chan net.Conn, 2)
	sink, flood := filepath.Join(l.dir, "sink.sock"), filepath.Join(l.dir, "flood.sock")
	serve(t, sink, func(c net.Conn) { stalled <- c })
	serve(t, flood, func(c net.Conn) {
		stalled <- c
		_, _ = c.Write(make([]byte, 8<<20))
	})
	t.Cleanup(func() {
		for {
			select {
			case c := <-stalled:
				_ = c.Close()
			default:
				return
			}
		}
	})
	l.primary.Route("run-a", host, 1, map[uint32]string{1025: sink, 1026: flood})
	vmSide := func(port uint32) string { return filepath.Join(l.dir, "vsock.sock_"+strconv.Itoa(int(port))) }
	lns, err := l.host.Listen("run-a", 1, map[uint32]string{1025: vmSide(1025), 1026: vmSide(1026)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lns.Close() })
	writer, err := net.Dial("unix", vmSide(1025))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	go func() { _, _ = writer.Write(make([]byte, 8<<20)) }()
	idle, err := net.Dial("unix", vmSide(1026))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = idle.Close() })
	// Long enough for the sockets that stopped reading to fill.
	time.Sleep(500 * time.Millisecond)

	l.proxy.Cut()
	for deadline := time.Now().Add(closedBound); ; time.Sleep(10 * time.Millisecond) {
		l.primary.mu.Lock()
		n := l.primary.open[host]
		l.primary.mu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d streams of the cut link still count against the host's cap", n)
		}
	}
	for deadline := time.Now().Add(closedBound); ; {
		_ = idle.SetWriteDeadline(time.Now().Add(50 * time.Millisecond))
		_, werr := idle.Write(make([]byte, 64<<10))
		if werr != nil && !errors.Is(werr, os.ErrDeadlineExceeded) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the host still holds a VM's connection that stopped reading after its link was cut")
		}
	}
}

// rejected is a stream the host opens; it records how it was refused.
type rejected struct {
	extra  []byte
	reason ssh.RejectionReason
	text   string
}

func (r *rejected) Accept() (ssh.Channel, <-chan *ssh.Request, error) {
	return nil, nil, errors.New("accepted a stream that should have been refused")
}

func (r *rejected) Reject(reason ssh.RejectionReason, text string) error {
	r.reason, r.text = reason, text
	return nil
}

func (r *rejected) ChannelType() string { return hostproto.ChannelStream }
func (r *rejected) ExtraData() []byte   { return r.extra }

// A socket that does not answer refuses the stream with the error, and
// never tells the host where the socket is on this machine.
func TestRefusalHidesTheSocketPath(t *testing.T) {
	t.Parallel()
	p := NewPrimary(nil, nil)
	path := filepath.Join(shortDir(t), "missing.sock")
	p.Route("run-a", host, 1, map[uint32]string{1025: path})
	nc := &rejected{extra: Target{RunID: "run-a", Generation: 1, Port: 1025}.payload()}
	p.Stream(context.Background(), host, nc)
	if nc.reason != ssh.ConnectionFailed || !strings.Contains(nc.text, "dial the socket of port 1025") {
		t.Fatalf("refused with %v %q", nc.reason, nc.text)
	}
	if strings.Contains(nc.text, path) || strings.Contains(nc.text, "missing.sock") {
		t.Fatalf("the refusal names the socket: %q", nc.text)
	}
}

// failingListener fails one Accept, then hands out one connection, then
// reads as closed.
type failingListener struct {
	net.Listener
	calls chan struct{}
	conn  net.Conn
	n     int
}

func (f *failingListener) Accept() (net.Conn, error) {
	f.calls <- struct{}{}
	f.n++
	switch f.n {
	case 1:
		return nil, &net.OpError{Op: "accept", Net: "unix", Err: os.NewSyscallError("accept4", syscall.EMFILE)}
	case 2:
		return f.conn, nil
	}
	return nil, net.ErrClosed
}

// An Accept that fails, such as with no file descriptor left, is tried
// again; a closed listener stops the port.
func TestAcceptRetriesUntilClosed(t *testing.T) {
	t.Parallel()
	vm, ours := net.Pipe()
	ln := &failingListener{calls: make(chan struct{}, 4), conn: ours}
	done := make(chan struct{})
	go func() {
		NewHost(nil).accept(ln, Target{RunID: "run-a", Generation: 1, Port: 1025})
		close(done)
	}()
	closedWithin(t, "a connection taken after a failed Accept", vm, closedBound)
	select {
	case <-done:
	case <-time.After(closedBound):
		t.Fatal("accept kept going after its listener closed")
	}
	if len(ln.calls) != 3 {
		t.Fatalf("Accept called %d times; want 3", len(ln.calls))
	}
}

func TestStreamRefusalLogs(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	p := NewPrimary(nil, nil)
	h := NewHost(nil)
	h.Linked(t.Context(), func(extra []byte) (ssh.Channel, error) {
		nc := &rejected{extra: extra}
		p.Stream(t.Context(), host, nc)
		return nil, errors.New(nc.text)
	})
	for _, run := range []string{"run-a", "run-b"} {
		target := Target{RunID: run, Generation: 3, Port: 1025}
		p.Route(run, host, 3, map[uint32]string{1025: filepath.Join(shortDir(t), "missing.sock")})
		for range 10 {
			a, b := net.Pipe()
			h.carry(a, target)
			_ = b.Close()
		}
		got := logs.String()
		for _, message := range []string{"cannot open stream to primary", "refused stream from host"} {
			if strings.Count(got, message) != 1 {
				t.Fatalf("want one %q, got %q", message, got)
			}
		}
		for _, field := range []string{"run=" + run, "generation=3", "port=1025", "dial the socket"} {
			if strings.Count(got, field) != 2 {
				t.Fatalf("want %q once at each end, got %q", field, got)
			}
		}
		if strings.Contains(got, "missing.sock") {
			t.Fatal("socket path in refusal log")
		}
		logs.Reset()
	}
}
