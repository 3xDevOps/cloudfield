package server

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest/home"
	"github.com/3xDevOps/cloudfield/internal/hosthome"
	"github.com/3xDevOps/cloudfield/internal/hostproto"
	"github.com/3xDevOps/cloudfield/internal/hosttunnel"
)

const streamWait = 5 * time.Second

// streamTestConn stands for one worker's connection. OpenGuest records
// what it was asked to open and opens nothing.
type streamTestConn struct {
	name string

	mu     sync.Mutex
	opened [][]byte
}

var errStreamTestOpen = errors.New("the test connection opens no stream")

func (c *streamTestConn) OpenGuest(_ context.Context, extra []byte) (ssh.Channel, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.opened = append(c.opened, extra)
	return nil, errStreamTestOpen
}

// streamBench is a workerStreams over links and reservations a test sets.
type streamBench struct {
	streams *workerStreams[*streamTestConn]
	dataDir string

	mu sync.Mutex
	// links is the connection each worker's admitted link is on.
	links map[string]*streamTestConn
	// made is the worker each session's generation is made on.
	made map[string]string
}

func madeKey(session string, generation int64) string { return fmt.Sprintf("%s/%d", session, generation) }

func (b *streamBench) link(worker string, conn *streamTestConn) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if conn == nil {
		delete(b.links, worker)
		return
	}
	b.links[worker] = conn
}

func (b *streamBench) make(session string, generation int64, worker string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if worker == "" {
		delete(b.made, madeKey(session, generation))
		return
	}
	b.made[madeKey(session, generation)] = worker
}

func newStreamBench(t *testing.T) *streamBench {
	t.Helper()
	// A short directory, so that socket paths fit a sun_path.
	dir, err := os.MkdirTemp("", "ws")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	b := &streamBench{dataDir: dir, links: map[string]*streamTestConn{}, made: map[string]string{}}
	b.streams = newWorkerStreams(dir,
		func(_ context.Context, worker string) (*streamTestConn, bool, error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			conn := b.links[worker]
			if conn == nil {
				return nil, false, errors.New("no admitted link from this worker is open")
			}
			return conn, false, nil
		},
		func(session string, generation int64) (string, error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			worker := b.made[madeKey(session, generation)]
			if worker == "" {
				return "", errors.New("no create is reserved")
			}
			return worker, nil
		})
	return b
}

// echoSocket answers each line on a new unix socket at path with name, a
// colon and the line.
func echoSocket(t *testing.T, path, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				r := bufio.NewReader(c)
				for {
					line, readErr := r.ReadString('\n')
					if readErr != nil {
						return
					}
					if _, readErr = fmt.Fprintf(c, "%s:%s", name, line); readErr != nil {
						return
					}
				}
			}()
		}
	}()
}

// workerEnd is the worker's end of an SSH connection whose streams the
// bench takes as conn's.
func (b *streamBench) workerEnd(t *testing.T, conn *streamTestConn) *ssh.Client {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		c, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		sconn, chans, reqs, acceptErr := ssh.NewServerConn(c, cfg)
		if acceptErr != nil {
			return
		}
		go ssh.DiscardRequests(reqs)
		// As sshd's, the context ends with the connection.
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			_ = sconn.Wait()
			cancel()
		}()
		for nc := range chans {
			go b.streams.Stream(ctx, conn, nc)
		}
	}()
	client, err := ssh.Dial("tcp", ln.Addr().String(), &ssh.ClientConfig{User: "worker", HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: streamWait})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func streamTarget(t *testing.T, run string, generation int64, port uint32) []byte {
	t.Helper()
	extra, err := json.Marshal(hosttunnel.Target{RunID: run, Generation: generation, Port: port})
	if err != nil {
		t.Fatal(err)
	}
	return extra
}

// askStream writes line on ch and returns the line it is answered.
func askStream(t *testing.T, ch ssh.Channel, line string) string {
	t.Helper()
	type answer struct {
		line string
		err  error
	}
	done := make(chan answer, 1)
	go func() {
		if _, err := fmt.Fprintf(ch, "%s\n", line); err != nil {
			done <- answer{"", err}
			return
		}
		got, err := bufio.NewReader(ch).ReadString('\n')
		done <- answer{strings.TrimSuffix(got, "\n"), err}
	}()
	select {
	case a := <-done:
		if a.err != nil {
			t.Fatalf("the stream gave no answer: %v", a.err)
		}
		return a.line
	case <-time.After(streamWait):
		_ = ch.Close()
		t.Fatalf("no answer within %s", streamWait)
		return ""
	}
}

func closesWithin(t *testing.T, what string, ch ssh.Channel) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, ch)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(streamWait):
		_ = ch.Close()
		t.Fatalf("%s: still open after %s", what, streamWait)
	}
}

// refusedStream is a stream a worker opens; it records how it was refused.
type refusedStream struct {
	extra    []byte
	refused  bool
	accepted bool
	reason   ssh.RejectionReason
	text     string
}

func (r *refusedStream) Accept() (ssh.Channel, <-chan *ssh.Request, error) {
	r.accepted = true
	return nil, nil, errors.New("accepted a stream that should have been refused")
}

func (r *refusedStream) Reject(reason ssh.RejectionReason, text string) error {
	r.refused, r.reason, r.text = true, reason, text
	return nil
}

func (r *refusedStream) ChannelType() string { return hostproto.ChannelStream }
func (r *refusedStream) ExtraData() []byte   { return r.extra }

// A VM's stream to its home and to a socket its session mounts reaches
// that session's own socket, on the admitted link of the worker the
// session is made on.
func TestWorkerStreamReachesTheSessionsOwnSockets(t *testing.T) {
	t.Parallel()
	b := newStreamBench(t)
	conn := &streamTestConn{name: "worker-a"}
	b.link("worker-a", conn)
	b.make("run-a", 1, "worker-a")
	b.make("run-b", 1, "worker-a")
	echoSocket(t, hosthome.Socket(b.dataDir, "run-a"), "home-a")
	echoSocket(t, hosthome.Socket(b.dataDir, "run-b"), "home-b")
	echoSocket(t, filepath.Join(b.dataDir, "a.sock"), "socket-a")
	if err := b.streams.Route("run-a", "worker-a", 1, map[uint32]string{1025: filepath.Join(b.dataDir, "a.sock")}); err != nil {
		t.Fatal(err)
	}
	if err := b.streams.Route("run-b", "worker-a", 1, nil); err != nil {
		t.Fatal(err)
	}
	client := b.workerEnd(t, conn)
	for _, c := range []struct {
		run  string
		port uint32
		want string
	}{
		{"run-a", home.Port, "home-a:hello"},
		{"run-b", home.Port, "home-b:hello"},
		{"run-a", 1025, "socket-a:hello"},
	} {
		ch, reqs, err := client.OpenChannel(hostproto.ChannelStream, streamTarget(t, c.run, 1, c.port))
		if err != nil {
			t.Fatalf("stream to port %d of %s: %v", c.port, c.run, err)
		}
		go ssh.DiscardRequests(reqs)
		if got := askStream(t, ch, "hello"); got != c.want {
			t.Fatalf("port %d of %s answered %q; want %q", c.port, c.run, got, c.want)
		}
		_ = ch.Close()
	}
	// run-b's route maps no socket: run-a's is not its to reach.
	_, _, err := client.OpenChannel(hostproto.ChannelStream, streamTarget(t, "run-b", 1, 1025))
	var open *ssh.OpenChannelError
	if !errors.As(err, &open) || open.Reason != ssh.Prohibited {
		t.Fatalf("a stream to a port the session's route does not map: %v", err)
	}
}

// A stream is refused, before anything is accepted or dialed and the same
// way each time, unless it is on the connection that is the admitted link
// of the worker the session's standing create is on, at that generation.
func TestWorkerStreamRefusals(t *testing.T) {
	t.Parallel()
	admitted := &streamTestConn{name: "worker-a"}
	other := &streamTestConn{name: "worker-b"}
	stale := &streamTestConn{name: "worker-a, an earlier connection"}
	cases := []struct {
		name  string
		setup func(b *streamBench)
		from  *streamTestConn
		extra func(t *testing.T) []byte
	}{
		{name: "a session nobody routed", from: admitted,
			extra: func(t *testing.T) []byte { return streamTarget(t, "run-x", 1, home.Port) }},
		{name: "another generation", from: admitted,
			extra: func(t *testing.T) []byte { return streamTarget(t, "run-a", 2, home.Port) }},
		{name: "another worker's connection", from: other,
			extra: func(t *testing.T) []byte { return streamTarget(t, "run-a", 1, home.Port) }},
		{name: "a connection that is no longer the worker's link", from: stale,
			extra: func(t *testing.T) []byte { return streamTarget(t, "run-a", 1, home.Port) }},
		{name: "a worker with no admitted link", from: admitted,
			setup: func(b *streamBench) { b.link("worker-a", nil) },
			extra: func(t *testing.T) []byte { return streamTarget(t, "run-a", 1, home.Port) }},
		{name: "a create that no longer stands", from: admitted,
			setup: func(b *streamBench) { b.make("run-a", 1, "") },
			extra: func(t *testing.T) []byte { return streamTarget(t, "run-a", 1, home.Port) }},
		{name: "a create that stands on another worker", from: admitted,
			setup: func(b *streamBench) { b.make("run-a", 1, "worker-b") },
			extra: func(t *testing.T) []byte { return streamTarget(t, "run-a", 1, home.Port) }},
		{name: "a session routed on another worker", from: admitted,
			extra: func(t *testing.T) []byte { return streamTarget(t, "run-c", 1, home.Port) }},
		{name: "no target", from: admitted,
			extra: func(*testing.T) []byte { return []byte("{") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			b := newStreamBench(t)
			b.link("worker-a", admitted)
			b.link("worker-b", other)
			b.make("run-a", 1, "worker-a")
			b.make("run-c", 1, "worker-b")
			echoSocket(t, hosthome.Socket(b.dataDir, "run-a"), "home-a")
			echoSocket(t, hosthome.Socket(b.dataDir, "run-c"), "home-c")
			if err := b.streams.Route("run-a", "worker-a", 1, nil); err != nil {
				t.Fatal(err)
			}
			if err := b.streams.Route("run-c", "worker-b", 1, nil); err != nil {
				t.Fatal(err)
			}
			if c.setup != nil {
				c.setup(b)
			}
			nc := &refusedStream{extra: c.extra(t)}
			b.streams.Stream(context.Background(), c.from, nc)
			if nc.accepted || !nc.refused || nc.reason != ssh.Prohibited || nc.text != "no such session" {
				t.Fatalf("accepted %v, refused %v with %v %q; want one refusal that tells no session from another", nc.accepted, nc.refused, nc.reason, nc.text)
			}
		})
	}
}

// A route is made only for a create that stands on the worker it names,
// and only to sockets a route may carry.
func TestWorkerRouteNeedsAStandingCreate(t *testing.T) {
	t.Parallel()
	b := newStreamBench(t)
	b.make("run-a", 1, "worker-a")
	socket := func(port uint32, path string) map[uint32]string { return map[uint32]string{port: path} }
	for _, c := range []struct {
		name       string
		run        domain.RunID
		worker     string
		generation int64
		sockets    map[uint32]string
	}{
		{"no create", "run-x", "worker-a", 1, nil},
		{"another generation", "run-a", "worker-a", 2, nil},
		{"another worker", "run-a", "worker-b", 1, nil},
		{"no worker", "run-a", "", 1, nil},
		{"the home's port", "run-a", "worker-a", 1, socket(home.Port, "/x.sock")},
		{"no port", "run-a", "worker-a", 1, socket(0, "/x.sock")},
		{"a path that is not set", "run-a", "worker-a", 1, socket(1025, "")},
		{"a relative path", "run-a", "worker-a", 1, socket(1025, "x.sock")},
	} {
		if err := b.streams.Route(c.run, c.worker, c.generation, c.sockets); err == nil {
			t.Fatalf("%s: routed", c.name)
		}
	}
	if _, err := b.streams.DialGuest(context.Background(), "run-a", 1024); !errors.Is(err, hosttunnel.ErrNoRoute) {
		t.Fatalf("a refused route left the session reachable: %v", err)
	}
}

// An open stream closes when its session's route ends, when a later route
// replaces it and when its worker's routes end, and no later stream of
// the ended route is taken.
func TestWorkerStreamsCloseWithTheirRoute(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(b *streamBench) error{
		"End":       func(b *streamBench) error { b.streams.End("run-a"); return nil },
		"EndWorker": func(b *streamBench) error { b.streams.EndWorker("worker-a"); return nil },
		"a later generation": func(b *streamBench) error {
			b.make("run-a", 2, "worker-a")
			return b.streams.Route("run-a", "worker-a", 2, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newStreamBench(t)
			conn := &streamTestConn{name: "worker-a"}
			b.link("worker-a", conn)
			b.make("run-a", 1, "worker-a")
			echoSocket(t, hosthome.Socket(b.dataDir, "run-a"), "home-a")
			if err := b.streams.Route("run-a", "worker-a", 1, nil); err != nil {
				t.Fatal(err)
			}
			client := b.workerEnd(t, conn)
			ch, reqs, err := client.OpenChannel(hostproto.ChannelStream, streamTarget(t, "run-a", 1, home.Port))
			if err != nil {
				t.Fatal(err)
			}
			go ssh.DiscardRequests(reqs)
			if got := askStream(t, ch, "hello"); got != "home-a:hello" {
				t.Fatalf("answered %q", got)
			}
			if err = end(b); err != nil {
				t.Fatal(err)
			}
			closesWithin(t, "the stream of an ended route", ch)
			if _, _, err = client.OpenChannel(hostproto.ChannelStream, streamTarget(t, "run-a", 1, home.Port)); err == nil {
				t.Fatal("a stream of the ended route was taken")
			}
		})
	}
}

// A stream that is open ends with its connection, and the route stays for
// the worker's next link: a stream on the earlier connection is refused
// and one on the new link is carried.
func TestWorkerStreamFollowsTheAdmittedLink(t *testing.T) {
	t.Parallel()
	b := newStreamBench(t)
	first := &streamTestConn{name: "first"}
	b.link("worker-a", first)
	b.make("run-a", 1, "worker-a")
	echoSocket(t, hosthome.Socket(b.dataDir, "run-a"), "home-a")
	if err := b.streams.Route("run-a", "worker-a", 1, nil); err != nil {
		t.Fatal(err)
	}
	firstEnd := b.workerEnd(t, first)
	ch, reqs, err := firstEnd.OpenChannel(hostproto.ChannelStream, streamTarget(t, "run-a", 1, home.Port))
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(reqs)
	if got := askStream(t, ch, "hello"); got != "home-a:hello" {
		t.Fatalf("answered %q", got)
	}

	second := &streamTestConn{name: "second"}
	b.link("worker-a", second)
	if _, _, err = firstEnd.OpenChannel(hostproto.ChannelStream, streamTarget(t, "run-a", 1, home.Port)); err == nil {
		t.Fatal("a stream was taken on a connection that is no longer the worker's link")
	}
	_ = firstEnd.Close()
	closesWithin(t, "the stream of a closed connection", ch)

	secondEnd := b.workerEnd(t, second)
	ch, reqs, err = secondEnd.OpenChannel(hostproto.ChannelStream, streamTarget(t, "run-a", 1, home.Port))
	if err != nil {
		t.Fatalf("a stream on the worker's new link: %v", err)
	}
	go ssh.DiscardRequests(reqs)
	if got := askStream(t, ch, "again"); got != "home-a:again" {
		t.Fatalf("answered %q", got)
	}
}

// The controller's own stream into a VM is opened on the link its worker
// has open now, names the route's generation, and is not opened once the
// create no longer stands.
func TestWorkerDialGuestUsesTheCurrentLink(t *testing.T) {
	t.Parallel()
	b := newStreamBench(t)
	first, second := &streamTestConn{name: "first"}, &streamTestConn{name: "second"}
	b.link("worker-a", first)
	b.make("run-a", 3, "worker-a")
	if err := b.streams.Route("run-a", "worker-a", 3, nil); err != nil {
		t.Fatal(err)
	}
	b.link("worker-a", second)
	if _, err := b.streams.DialGuest(context.Background(), "run-a", 1024); !errors.Is(err, errStreamTestOpen) {
		t.Fatalf("DialGuest: %v", err)
	}
	if len(first.opened) != 0 || len(second.opened) != 1 {
		t.Fatalf("opened %d streams on the earlier connection and %d on the link", len(first.opened), len(second.opened))
	}
	var got hosttunnel.Target
	if err := json.Unmarshal(second.opened[0], &got); err != nil || got != (hosttunnel.Target{RunID: "run-a", Generation: 3, Port: 1024}) {
		t.Fatalf("the stream names %+v (%v)", got, err)
	}

	b.make("run-a", 3, "")
	if _, err := b.streams.DialGuest(context.Background(), "run-a", 1024); err == nil || errors.Is(err, errStreamTestOpen) {
		t.Fatalf("DialGuest for a create that no longer stands: %v", err)
	}
	b.link("worker-a", nil)
	b.make("run-a", 3, "worker-a")
	if _, err := b.streams.DialGuest(context.Background(), "run-a", 1024); err == nil || errors.Is(err, errStreamTestOpen) {
		t.Fatalf("DialGuest with no admitted link: %v", err)
	}
	if len(second.opened) != 1 {
		t.Fatalf("a refused DialGuest opened a stream")
	}
}
