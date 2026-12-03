package hosttunnel

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/home"
	"github.com/3xDevOps/cloudfield/internal/hostlink"
	"github.com/3xDevOps/cloudfield/internal/hostlink/linktest"
	"github.com/3xDevOps/cloudfield/internal/hostproto"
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
	echo("vm"+port)(bufConn{c, r})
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
				for nc := range chans {
					go l.primary.Stream(context.Background(), host, nc)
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
	_ = c.SetReadDeadline(time.Now().Add(closedBound))
	if _, err := fmt.Fprintf(c, "%s\n", line); err != nil {
		return "", err
	}
	got, err := bufio.NewReader(c).ReadString('\n')
	return strings.TrimSuffix(got, "\n"), err
}

// closedWithin waits for c to read as closed.
func closedWithin(t *testing.T, what string, c net.Conn, bound time.Duration) {
	t.Helper()
	start := time.Now()
	_ = c.SetReadDeadline(time.Now().Add(bound + time.Second))
	if _, err := io.Copy(io.Discard, c); err != nil && !errors.Is(err, net.ErrClosed) && !strings.Contains(err.Error(), "closed") && !errors.Is(err, io.EOF) {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			t.Fatalf("%s: still open after %s", what, time.Since(start))
		}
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
	if got, err := say(conn, "ping"); err != nil || got != "vm1024:ping" {
		t.Fatalf("guest stream answered %q, %v", got, err)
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
		c, err := net.Dial("unix", vmSide(port))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	if got, err := say(dial(1025), "hello"); err != nil || got != "agent:hello" {
		t.Fatalf("stream to a forwarded socket answered %q, %v", got, err)
	}
	closedWithin(t, "a port the map does not hold", dial(1026), time.Second)
	closedWithin(t, "a home socket that does not answer", dial(home.Port), time.Second)
	serve(t, filepath.Join(l.dir, "run-a-home.sock"), echo("home"))
	if got, err := say(dial(home.Port), "ls"); err != nil || got != "home:ls" {
		t.Fatalf("stream to the home answered %q, %v", got, err)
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

// Streams over the caps are refused with the reason; one that closes,
// either way, makes room.
func TestStreamCaps(t *testing.T) {
	t.Parallel()
	l := newLink(t)
	l.primary.maxPort, l.primary.maxHost = 2, 3
	sock := filepath.Join(l.dir, "agent.sock")
	serve(t, sock, echo("agent"))
	l.primary.Route("run-a", host, 1, map[uint32]string{1025: sock})
	vmSide := filepath.Join(l.dir, "vsock.sock_1025")
	lns, err := l.host.Listen("run-a", 1, map[uint32]string{1025: vmSide})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lns.Close() })
	for i := range 4 {
		deadline := time.Now().Add(closedBound)
		for {
			h, err := net.Dial("unix", vmSide)
			if err != nil {
				t.Fatal(err)
			}
			got, err := say(h, "x")
			_ = h.Close()
			if err == nil && got == "agent:x" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("host stream %d after the ones before it closed: %q, %v", i, got, err)
			}
			time.Sleep(10 * time.Millisecond)
		}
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
	l.primary.Route("run-b", host, 1, nil)
	ctx := context.Background()
	var open []net.Conn
	for range 2 {
		c, err := l.primary.DialGuest(ctx, "run-a", guest.APIPort)
		if err != nil {
			t.Fatal(err)
		}
		open = append(open, c)
	}
	if _, err := l.primary.DialGuest(ctx, "run-a", guest.APIPort); err == nil || !strings.Contains(err.Error(), "has 2 tunnel streams open on port 1024, the most one port may") {
		t.Fatalf("third stream on one port = %v", err)
	}
	c, err := l.primary.DialGuest(ctx, "run-a", guest.GitPort)
	if err != nil {
		t.Fatal(err)
	}
	open = append(open, c)
	h, err := net.Dial("unix", vmSide)
	if err != nil {
		t.Fatal(err)
	}
	closedWithin(t, "a host stream over the host's cap", h, time.Second)
	if _, err = l.primary.DialGuest(ctx, "run-b", guest.APIPort); err == nil || err.Error() != "this machine has 3 tunnel streams open, the most a host may" {
		t.Fatalf("fourth stream on the host = %v", err)
	}
	_ = open[0].Close()
	deadline := time.Now().Add(closedBound)
	for {
		c, err = l.primary.DialGuest(ctx, "run-a", guest.APIPort)
		if err == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no room after a stream closed: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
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
		g, err := l.primary.DialGuest(ctx, "run-a", guest.APIPort)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := say(g, "a"); err != nil || got != "vm1024:a" {
			t.Fatalf("guest stream answered %q, %v", got, err)
		}
		h, err := net.Dial("unix", vmSide)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := say(h, "b"); err != nil || got != "agent:b" {
			t.Fatalf("host stream answered %q, %v", got, err)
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
