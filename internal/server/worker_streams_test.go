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

// streamTestHomes records the homes started and stopped, in order.
type streamTestHomes struct {
	mu    sync.Mutex
	calls []string
	// fail is what Start answers.
	fail error
}

func (h *streamTestHomes) Start(_ context.Context, runID string, cfg home.Config) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, fmt.Sprintf("start %s uid %d shares %d", runID, cfg.UID, len(cfg.Shares)))
	return h.fail
}

func (h *streamTestHomes) Stop(_ context.Context, runID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, "stop "+runID)
	return nil
}

func (h *streamTestHomes) took() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	calls := h.calls
	h.calls = nil
	return calls
}

// streamBench is a workerStreams over links and reservations a test sets.
type streamBench struct {
	streams *workerStreams[*streamTestConn]
	dataDir string
	homes   *streamTestHomes

	mu sync.Mutex
	// links is the connection each worker's admitted link is on.
	links map[string]*streamTestConn
	// made is the worker each session's generation is made on.
	made map[string]string
	// kept is the handover the records hold of each session's
	// generation.
	kept map[string]workerHandover
	// rows is the generation a session's record names now, where that is
	// not the one asked about.
	rows map[string]int64
}

func madeKey(session string, generation int64) string {
	return fmt.Sprintf("%s/%d", session, generation)
}

// specOf is the sum the bench's reservation of generation of session
// keeps of its spec.
func specOf(session string, generation int64) string {
	return "sum of " + madeKey(session, generation)
}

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
	b := &streamBench{dataDir: dir, homes: &streamTestHomes{}, links: map[string]*streamTestConn{}, made: map[string]string{}, rows: map[string]int64{}, kept: map[string]workerHandover{}}
	b.restart(t)
	return b
}

// restart replaces the streams as a restarted controller does: over the
// same directory, links and reservations.
func (b *streamBench) restart(t *testing.T) {
	t.Helper()
	streams, err := newWorkerStreams(b.dataDir, filepath.Join(b.dataDir, "routes"), b.homes,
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
		},
		func(_ context.Context, session string, generation int64) (string, error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.made[madeKey(session, generation)] == "" {
				return "", errors.New("no create is reserved")
			}
			if row, moved := b.rows[session]; moved && row != generation {
				return "", errors.New("the session is not placed at that generation now")
			}
			return specOf(session, generation), nil
		},
		func(_ context.Context, run domain.RunID, from int64) (workerHandover, error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			h, ok := b.kept[madeKey(string(run), from)]
			if !ok {
				return workerHandover{}, errors.New("no handover is kept")
			}
			return h, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.streams = streams
	b.mu.Unlock()
}

func (b *streamBench) current() *workerStreams[*streamTestConn] {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.streams
}

// serve serves run at generation with a home and ports.
func (b *streamBench) serve(t *testing.T, run string, generation int64, ports map[uint32]string) {
	t.Helper()
	if err := b.streams.Serve(context.Background(), run, generation, specOf(run, generation), &home.Config{UID: 1000, GID: 1000}, ports); err != nil {
		t.Fatal(err)
	}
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
			go b.current().Stream(ctx, conn, nc)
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
	b.serve(t, "run-a", 1, map[uint32]string{1025: filepath.Join(b.dataDir, "a.sock")})
	b.serve(t, "run-b", 1, nil)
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
	target := func(run string, generation int64) func(*testing.T) []byte {
		return func(t *testing.T) []byte { return streamTarget(t, run, generation, home.Port) }
	}
	cases := []struct {
		name  string
		setup func(b *streamBench)
		from  *streamTestConn
		extra func(t *testing.T) []byte
	}{
		{name: "a session nobody serves", from: admitted, extra: target("run-x", 1)},
		{name: "another generation", from: admitted, extra: target("run-a", 2)},
		{name: "another worker's connection", from: other, extra: target("run-a", 1)},
		{name: "a connection that is no longer the worker's link", from: stale, extra: target("run-a", 1)},
		{name: "a worker with no admitted link", from: admitted, extra: target("run-a", 1),
			setup: func(b *streamBench) { b.link("worker-a", nil) }},
		{name: "a create that no longer stands", from: admitted, extra: target("run-a", 1),
			setup: func(b *streamBench) { b.make("run-a", 1, "") }},
		{name: "a create that stands on another worker", from: admitted, extra: target("run-a", 1),
			setup: func(b *streamBench) { b.make("run-a", 1, "worker-b") }},
		{name: "a session served on another worker", from: admitted, extra: target("run-c", 1)},
		{name: "no target", from: admitted, extra: func(*testing.T) []byte { return []byte("{") }},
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
			b.serve(t, "run-a", 1, nil)
			b.serve(t, "run-c", 1, nil)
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

// Nothing is served without a standing create of that generation, for a
// name that is no session's, or to a socket no route may carry, and what
// is refused starts no home.
func TestWorkerServeNeedsAStandingCreate(t *testing.T) {
	t.Parallel()
	b := newStreamBench(t)
	b.make("run-a", 1, "worker-a")
	b.make("../run-a", 1, "worker-a")
	socket := func(port uint32, path string) map[uint32]string { return map[uint32]string{port: path} }
	for _, c := range []struct {
		name       string
		run        string
		generation int64
		ports      map[uint32]string
	}{
		{"no create", "run-x", 1, nil},
		{"another generation", "run-a", 2, nil},
		{"a name with a path in it", "../run-a", 1, nil},
		{"the home's port", "run-a", 1, socket(home.Port, "/x.sock")},
		{"no port", "run-a", 1, socket(0, "/x.sock")},
		{"a path that is not set", "run-a", 1, socket(1025, "")},
		{"a relative path", "run-a", 1, socket(1025, "x.sock")},
	} {
		if err := b.streams.Serve(context.Background(), c.run, c.generation, specOf(c.run, c.generation), &home.Config{}, c.ports); err == nil {
			t.Fatalf("%s: served", c.name)
		}
	}
	if calls := b.homes.took(); len(calls) != 0 {
		t.Fatalf("a refused Serve reached the homes: %v", calls)
	}
	if _, err := b.streams.DialGuest(context.Background(), "run-a", 1024); !errors.Is(err, hosttunnel.ErrNoRoute) {
		t.Fatalf("a refused Serve left the session reachable: %v", err)
	}
}

// Serve starts the session's own home, after stopping one an earlier
// create left, and End stops it. A VM with no home gets no unit and no
// stream to the home's port, and a home that does not start serves
// nothing.
func TestWorkerServeRunsTheSessionsHome(t *testing.T) {
	t.Parallel()
	b := newStreamBench(t)
	conn := &streamTestConn{name: "worker-a"}
	b.link("worker-a", conn)
	b.make("run-a", 1, "worker-a")
	ctx := context.Background()
	files := &home.Config{UID: 1001, GID: 1001, Shares: []home.Share{{Source: "/srv/home"}}}
	if err := b.streams.Serve(ctx, "run-a", 1, specOf("run-a", 1), files, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(b.homes.took(), "; "), "stop run-a; start run-a uid 1001 shares 1"; got != want {
		t.Fatalf("Serve with a home: %q; want %q", got, want)
	}
	b.make("run-a", 2, "worker-a")
	if err := b.streams.Serve(ctx, "run-a", 2, specOf("run-a", 2), nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(b.homes.took(), "; "); got != "stop run-a" {
		t.Fatalf("Serve with no home: %q", got)
	}
	echoSocket(t, hosthome.Socket(b.dataDir, "run-a"), "home-a")
	nc := &refusedStream{extra: streamTarget(t, "run-a", 2, home.Port)}
	b.streams.Stream(ctx, conn, nc)
	if nc.accepted || nc.reason != ssh.Prohibited {
		t.Fatalf("a VM with no home reached a home: accepted %v, refused %v %q", nc.accepted, nc.reason, nc.text)
	}
	if err := b.streams.End(ctx, "run-a"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(b.homes.took(), "; "); got != "stop run-a" {
		t.Fatalf("End: %q", got)
	}

	b.homes.fail = errors.New("the unit did not start")
	if err := b.streams.Serve(ctx, "run-a", 1, specOf("run-a", 1), files, nil); err == nil {
		t.Fatal("served with a home that did not start")
	}
	nc = &refusedStream{extra: streamTarget(t, "run-a", 1, home.Port)}
	b.streams.Stream(ctx, conn, nc)
	if nc.accepted || nc.text != "no such session" {
		t.Fatalf("a session whose home did not start is served: accepted %v, refused %q", nc.accepted, nc.text)
	}
}

// An open stream closes when its session ends, when a later create is
// served and when its worker's sessions end, and no later stream of what
// ended is taken.
func TestWorkerStreamsCloseWithTheirRoute(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(b *streamBench) error{
		"End":       func(b *streamBench) error { return b.streams.End(context.Background(), "run-a") },
		"EndWorker": func(b *streamBench) error { return b.streams.EndWorker(context.Background(), "worker-a") },
		"a later generation": func(b *streamBench) error {
			b.make("run-a", 2, "worker-a")
			return b.streams.Serve(context.Background(), "run-a", 2, specOf("run-a", 2), &home.Config{}, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newStreamBench(t)
			conn := &streamTestConn{name: "worker-a"}
			b.link("worker-a", conn)
			b.make("run-a", 1, "worker-a")
			echoSocket(t, hosthome.Socket(b.dataDir, "run-a"), "home-a")
			b.serve(t, "run-a", 1, nil)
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
	b.serve(t, "run-a", 1, nil)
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

// A restarted controller serves the VMs it left running from what it
// stored, starts and stops no home for it, and asks of each stream what
// it asks of any: one whose create no longer stands is refused. A session
// that ended before the restart is not served after it.
func TestWorkerRoutesOutliveARestart(t *testing.T) {
	t.Parallel()
	b := newStreamBench(t)
	conn := &streamTestConn{name: "worker-a"}
	b.link("worker-a", conn)
	for _, run := range []string{"run-a", "run-b", "run-c"} {
		b.make(run, 1, "worker-a")
		echoSocket(t, hosthome.Socket(b.dataDir, run), "home-"+run)
	}
	echoSocket(t, filepath.Join(b.dataDir, "a.sock"), "socket-a")
	b.serve(t, "run-a", 1, map[uint32]string{1025: filepath.Join(b.dataDir, "a.sock")})
	b.serve(t, "run-b", 1, nil)
	b.serve(t, "run-c", 1, nil)
	if err := b.streams.End(context.Background(), "run-c"); err != nil {
		t.Fatal(err)
	}
	b.homes.took()

	b.restart(t)
	if calls := b.homes.took(); len(calls) != 0 {
		t.Fatalf("a restart reached the homes: %v", calls)
	}
	b.make("run-b", 1, "")
	client := b.workerEnd(t, conn)
	for port, want := range map[uint32]string{home.Port: "home-run-a:hello", 1025: "socket-a:hello"} {
		ch, reqs, err := client.OpenChannel(hostproto.ChannelStream, streamTarget(t, "run-a", 1, port))
		if err != nil {
			t.Fatalf("stream to port %d after a restart: %v", port, err)
		}
		go ssh.DiscardRequests(reqs)
		if got := askStream(t, ch, "hello"); got != want {
			t.Fatalf("port %d answered %q; want %q", port, got, want)
		}
		_ = ch.Close()
	}
	for _, run := range []string{"run-b", "run-c"} {
		nc := &refusedStream{extra: streamTarget(t, run, 1, home.Port)}
		b.streams.Stream(context.Background(), conn, nc)
		if nc.accepted || nc.text != "no such session" {
			t.Fatalf("%s is served after the restart: accepted %v, refused %q", run, nc.accepted, nc.text)
		}
	}
}

// A stored route that does not read stops the controller's streams from
// starting, rather than serve a session by half of what was stored.
func TestWorkerStoredRouteMustRead(t *testing.T) {
	t.Parallel()
	for name, stored := range map[string]string{
		"not JSON":      "{",
		"no worker":     `{"generation":1}`,
		"no generation": `{"worker":"worker-a"}`,
		"a home port":   `{"worker":"worker-a","generation":1,"sockets":{"1023":"/x.sock"}}`,
		"a loose path":  `{"worker":"worker-a","generation":1,"sockets":{"1025":"x.sock"}}`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "run-a.json"), []byte(stored), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := newWorkerStreams[*streamTestConn](dir, dir, &streamTestHomes{}, nil, nil, nil, nil)
		if err == nil {
			t.Fatalf("%s: the streams started", name)
		}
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
	b.serve(t, "run-a", 3, nil)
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

// A route that Ended stopped carries nothing, also after a restart, and
// Routed serves it again from what was stored: the same home and sockets,
// for exactly the generation and worker that were served. Routed changes
// nothing of a route that is served, and Ended nothing of another
// generation's.
func TestWorkerRouteStopsAndIsServedAgain(t *testing.T) {
	t.Parallel()
	b := newStreamBench(t)
	ctx := context.Background()
	conn := &streamTestConn{name: "worker-a"}
	b.link("worker-a", conn)
	b.make("run-a", 1, "worker-a")
	echoSocket(t, hosthome.Socket(b.dataDir, "run-a"), "home-a")
	echoSocket(t, filepath.Join(b.dataDir, "a.sock"), "socket-a")
	b.serve(t, "run-a", 1, map[uint32]string{1025: filepath.Join(b.dataDir, "a.sock")})
	b.homes.took()
	client := b.workerEnd(t, conn)
	open := func(port uint32) (ssh.Channel, error) {
		ch, reqs, err := client.OpenChannel(hostproto.ChannelStream, streamTarget(t, "run-a", 1, port))
		if err == nil {
			go ssh.DiscardRequests(reqs)
		}
		return ch, err
	}
	ch, err := open(home.Port)
	if err != nil {
		t.Fatal(err)
	}

	if err = b.streams.Ended(ctx, "run-a", 2); err != nil {
		t.Fatal(err)
	}
	if got := askStream(t, ch, "hello"); got != "home-a:hello" {
		t.Fatalf("after another generation ended the stream answered %q", got)
	}
	if err = b.streams.Routed(ctx, "run-a", "worker-a", 1); err != nil {
		t.Fatalf("Routed for a route that is served: %v", err)
	}
	if calls := b.homes.took(); len(calls) != 0 {
		t.Fatalf("a route that is served reached the homes: %v", calls)
	}

	if err = b.streams.Ended(ctx, "run-a", 1); err != nil {
		t.Fatal(err)
	}
	closesWithin(t, "the stream of a stopped route", ch)
	if got := strings.Join(b.homes.took(), "; "); got != "stop run-a" {
		t.Fatalf("Ended: %q", got)
	}
	b.restart(t)
	if _, err = open(home.Port); err == nil {
		t.Fatal("a stopped route carried a stream after a restart")
	}
	if _, err = b.streams.DialGuest(ctx, "run-a", 1024); !errors.Is(err, hosttunnel.ErrNoRoute) {
		t.Fatalf("DialGuest on a stopped route: %v", err)
	}

	for name, routed := range map[string]func() error{
		"a session nothing was served for": func() error { return b.streams.Routed(ctx, "run-x", "worker-a", 1) },
		"another generation":               func() error { return b.streams.Routed(ctx, "run-a", "worker-a", 2) },
		"another worker":                   func() error { return b.streams.Routed(ctx, "run-a", "worker-b", 1) },
	} {
		if err = routed(); err == nil {
			t.Fatalf("Routed for %s: nil", name)
		}
	}
	b.make("run-a", 1, "")
	if err = b.streams.Routed(ctx, "run-a", "worker-a", 1); err == nil {
		t.Fatal("Routed for a create that no longer stands: nil")
	}
	if calls := b.homes.took(); len(calls) != 0 {
		t.Fatalf("a refused Routed reached the homes: %v", calls)
	}

	b.make("run-a", 1, "worker-a")
	if err = b.streams.Routed(ctx, "run-a", "worker-a", 1); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(b.homes.took(), "; "), "stop run-a; start run-a uid 1000 shares 0"; got != want {
		t.Fatalf("Routed: %q; want %q", got, want)
	}
	for port, want := range map[uint32]string{home.Port: "home-a:hello", 1025: "socket-a:hello"} {
		if ch, err = open(port); err != nil {
			t.Fatalf("stream to port %d of a route served again: %v", port, err)
		}
		if got := askStream(t, ch, "hello"); got != want {
			t.Fatalf("port %d answered %q; want %q", port, got, want)
		}
	}

	// A release of another generation leaves the route, a stop asked
	// twice is one stop, and the release of this one forgets it.
	if err = b.streams.Released(ctx, "run-a", 2); err != nil {
		t.Fatal(err)
	}
	if got := askStream(t, ch, "still"); !strings.HasSuffix(got, ":still") {
		t.Fatalf("after another generation's release the stream answered %q", got)
	}
	for range 2 {
		if err = b.streams.Ended(ctx, "run-a", 1); err != nil {
			t.Fatal(err)
		}
	}
	closesWithin(t, "the stream of a route stopped twice", ch)
	if err = b.streams.Released(ctx, "run-a", 1); err != nil {
		t.Fatal(err)
	}
	b.restart(t)
	if err = b.streams.Routed(ctx, "run-a", "worker-a", 1); err == nil {
		t.Fatal("a released route was served again after a restart")
	}
}

// keep records a handover of run from a generation.
func (b *streamBench) keep(run string, from int64, h workerHandover) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.kept[madeKey(run, from)] = h
}

// A kept handover serves the generation it made from what the session
// was served before, on the worker that generation's create stands on.
// Unless the records hold exactly that handover and the destination's
// create stands, the source's route stays as it was. The release of the
// generation that left takes nothing from the one that came.
func TestWorkerRouteMovesWithAKeptHandover(t *testing.T) {
	t.Parallel()
	b := newStreamBench(t)
	ctx := context.Background()
	source, destination := &streamTestConn{name: "worker-a"}, &streamTestConn{name: "worker-b"}
	b.link("worker-a", source)
	b.link("worker-b", destination)
	b.make("run-a", 1, "worker-a")
	echoSocket(t, hosthome.Socket(b.dataDir, "run-a"), "home-a")
	echoSocket(t, filepath.Join(b.dataDir, "a.sock"), "socket-a")
	b.serve(t, "run-a", 1, map[uint32]string{1025: filepath.Join(b.dataDir, "a.sock")})
	b.homes.took()
	sourceEnd := b.workerEnd(t, source)
	ch, reqs, err := sourceEnd.OpenChannel(hostproto.ChannelStream, streamTarget(t, "run-a", 1, home.Port))
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(reqs)

	if err = b.streams.HandedOver(ctx, "run-a", 1, "worker-b", 2); err == nil {
		t.Fatal("served with no create of the destination")
	}
	b.make("run-a", 2, "worker-b")
	if err = b.streams.HandedOver(ctx, "run-a", 1, "worker-b", 2); err == nil {
		t.Fatal("served with no kept handover")
	}
	if err = b.streams.HandedOver(ctx, "run-a", 1, "worker-c", 2); err == nil {
		t.Fatal("served on a worker the destination's create is not on")
	}
	for name, h := range map[string]workerHandover{
		"from another worker":   {FromWorker: "worker-c", ToWorker: "worker-b", ToGeneration: 2},
		"to another worker":     {FromWorker: "worker-a", ToWorker: "worker-c", ToGeneration: 2},
		"to another generation": {FromWorker: "worker-a", ToWorker: "worker-b", ToGeneration: 3},
	} {
		b.keep("run-a", 1, h)
		if err = b.streams.HandedOver(ctx, "run-a", 1, "worker-b", 2); err == nil {
			t.Fatalf("served under a handover kept %s", name)
		}
	}
	kept := workerHandover{FromWorker: "worker-a", ToWorker: "worker-b", ToGeneration: 2}
	b.keep("run-a", 1, kept)
	b.keep("run-a", 3, kept)
	if err = b.streams.HandedOver(ctx, "run-a", 3, "worker-b", 2); err == nil {
		t.Fatal("served from a generation nothing is stored for")
	}
	if calls := b.homes.took(); len(calls) != 0 {
		t.Fatalf("a refused handover reached the homes: %v", calls)
	}
	if got := askStream(t, ch, "hello"); got != "home-a:hello" {
		t.Fatalf("after refused handovers the source's stream answered %q", got)
	}

	// The home does not start: the move is kept, stopped, and the same
	// call serves it later, also after a restart.
	b.homes.fail = errors.New("the unit did not start")
	if err = b.streams.HandedOver(ctx, "run-a", 1, "worker-b", 2); err == nil {
		t.Fatal("served with a home that did not start")
	}
	closesWithin(t, "the source's stream after the handover", ch)
	nc := &refusedStream{extra: streamTarget(t, "run-a", 2, home.Port)}
	b.streams.Stream(ctx, destination, nc)
	if nc.accepted || nc.text != "no such session" {
		t.Fatalf("the destination was served with no home: accepted %v, refused %q", nc.accepted, nc.text)
	}
	if err = b.streams.Released(ctx, "run-a", 1); err != nil {
		t.Fatal(err)
	}
	b.homes.fail = nil
	b.homes.took()
	b.restart(t)
	if err = b.streams.Routed(ctx, "run-a", "worker-a", 1); err == nil {
		t.Fatal("the generation that left was served again")
	}
	if err = b.streams.HandedOver(ctx, "run-a", 1, "worker-b", 2); err != nil {
		t.Fatalf("HandedOver asked again: %v", err)
	}
	if got, want := strings.Join(b.homes.took(), "; "), "stop run-a; start run-a uid 1000 shares 0"; got != want {
		t.Fatalf("HandedOver: %q; want %q", got, want)
	}
	if err = b.streams.HandedOver(ctx, "run-a", 1, "worker-b", 2); err != nil {
		t.Fatalf("HandedOver asked a third time: %v", err)
	}
	if calls := b.homes.took(); len(calls) != 0 {
		t.Fatalf("a handover that is served reached the homes: %v", calls)
	}

	destinationEnd := b.workerEnd(t, destination)
	for port, want := range map[uint32]string{home.Port: "home-a:hello", 1025: "socket-a:hello"} {
		ch, reqs, err = destinationEnd.OpenChannel(hostproto.ChannelStream, streamTarget(t, "run-a", 2, port))
		if err != nil {
			t.Fatalf("stream to port %d of the destination: %v", port, err)
		}
		go ssh.DiscardRequests(reqs)
		if got := askStream(t, ch, "hello"); got != want {
			t.Fatalf("port %d answered %q; want %q", port, got, want)
		}
	}
	for _, generation := range []int64{1, 2} {
		nc = &refusedStream{extra: streamTarget(t, "run-a", generation, home.Port)}
		b.streams.Stream(ctx, source, nc)
		if nc.accepted || nc.text != "no such session" {
			t.Fatalf("the source's worker reached generation %d after the handover: accepted %v, refused %q", generation, nc.accepted, nc.text)
		}
	}
}

// servedRoute is what the bench's streams serve run-a now.
func (b *streamBench) servedRoute() (workerRoute, bool) {
	s := b.current()
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.routes["run-a"]
	return r, ok
}

// A generation is served with the spec its create was reserved for, once.
// A Serve with another spec, or with the same spec and another home or
// other sockets of this machine, is refused and leaves what is served, its
// home's unit and its stored route as they were.
func TestWorkerServeHoldsAGenerationToWhatItWasFirstServed(t *testing.T) {
	t.Parallel()
	b := newStreamBench(t)
	b.link("worker-a", &streamTestConn{name: "worker-a"})
	b.make("run-a", 1, "worker-a")
	ctx := context.Background()
	files := &home.Config{UID: 1000, GID: 1000, Shares: []home.Share{{Source: "/srv/home"}}}
	ports := map[uint32]string{1025: "/srv/coord/run-a/coord3.sock"}
	spec := specOf("run-a", 1)
	if err := b.streams.Serve(ctx, "run-a", 1, "sum of another spec", files, ports); err == nil {
		t.Fatal("served a spec the create was not reserved for")
	}
	if _, ok := b.servedRoute(); ok || len(b.homes.took()) != 0 {
		t.Fatal("a refused Serve left a route or touched the home")
	}
	if err := b.streams.Serve(ctx, "run-a", 1, spec, files, ports); err != nil {
		t.Fatal(err)
	}
	first, _ := b.servedRoute()
	stored, err := os.ReadFile(filepath.Join(b.dataDir, "routes", "run-a.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored), "env") || !strings.Contains(string(stored), spec) {
		t.Fatalf("the stored route is %s; want the spec's sum and nothing of the spec", stored)
	}
	b.homes.took()
	for name, serve := range map[string]func() error{
		"another spec on a placed replay": func() error {
			return b.streams.Serve(ctx, "run-a", 1, "sum of another spec", files, ports)
		},
		"no spec": func() error { return b.streams.Serve(ctx, "run-a", 1, "", files, ports) },
		"another socket for the same spec": func() error {
			return b.streams.Serve(ctx, "run-a", 1, spec, files, map[uint32]string{1025: "/srv/coord/run-b/coord3.sock"})
		},
		"one more socket for the same spec": func() error {
			return b.streams.Serve(ctx, "run-a", 1, spec, files, map[uint32]string{1025: ports[1025], 1026: "/srv/sign/agent.sock"})
		},
		"another home for the same spec": func() error {
			return b.streams.Serve(ctx, "run-a", 1, spec, &home.Config{UID: 1000, GID: 1000, Shares: []home.Share{{Source: "/srv/other"}}}, ports)
		},
		"another owner for the same spec": func() error {
			return b.streams.Serve(ctx, "run-a", 1, spec, &home.Config{UID: 0, GID: 0, Shares: files.Shares}, ports)
		},
		"no home for the same spec": func() error { return b.streams.Serve(ctx, "run-a", 1, spec, nil, ports) },
	} {
		if err = serve(); err == nil {
			t.Errorf("%s: served", name)
		}
		now, ok := b.servedRoute()
		after, readErr := os.ReadFile(filepath.Join(b.dataDir, "routes", "run-a.json"))
		if !ok || !now.serves(first) || now.Stopped || readErr != nil || string(after) != string(stored) {
			t.Fatalf("%s: what is served changed: %+v, stored %s, %v", name, now, after, readErr)
		}
		if took := b.homes.took(); len(took) != 0 {
			t.Fatalf("%s: the home's unit was touched: %v", name, took)
		}
	}
}

// The same Serve again changes nothing, before and after a restart of the
// controller: the home's unit is not restarted and the stored route is the
// same bytes.
func TestWorkerServeAgainIsTheSameAcrossARestart(t *testing.T) {
	t.Parallel()
	b := newStreamBench(t)
	b.link("worker-a", &streamTestConn{name: "worker-a"})
	b.make("run-a", 1, "worker-a")
	ctx := context.Background()
	files := func() *home.Config {
		return &home.Config{UID: 1000, GID: 1000, Shares: []home.Share{{Source: "/srv/home"}, {Source: "/srv/home", Subpath: ".gitconfig", ReadOnly: true}}}
	}
	ports := func() map[uint32]string { return map[uint32]string{1025: "/srv/coord/run-a/coord3.sock"} }
	serve := func() error { return b.current().Serve(ctx, "run-a", 1, specOf("run-a", 1), files(), ports()) }
	if err := serve(); err != nil {
		t.Fatal(err)
	}
	stored, err := os.ReadFile(filepath.Join(b.dataDir, "routes", "run-a.json"))
	if err != nil {
		t.Fatal(err)
	}
	b.homes.took()
	for _, when := range []string{"at once", "after a restart"} {
		if err = serve(); err != nil {
			t.Fatalf("the same Serve %s: %v", when, err)
		}
		after, readErr := os.ReadFile(filepath.Join(b.dataDir, "routes", "run-a.json"))
		if readErr != nil || string(after) != string(stored) {
			t.Fatalf("the same Serve %s rewrote the stored route: %s, %v", when, after, readErr)
		}
		if took := b.homes.took(); len(took) != 0 {
			t.Fatalf("the same Serve %s touched the home's unit: %v", when, took)
		}
		if r, ok := b.servedRoute(); !ok || r.Stopped || r.Generation != 1 {
			t.Fatalf("the same Serve %s left %+v served", when, r)
		}
		b.restart(t)
	}
}

// A controller that stops after a route is stored and before its home
// started leaves a route that serves nothing. The same Serve after the
// restart starts the home and serves it, and another spec is still
// refused there.
func TestWorkerServeFinishesAfterAStopBeforeTheHomeStarted(t *testing.T) {
	t.Parallel()
	b := newStreamBench(t)
	conn := &streamTestConn{name: "worker-a"}
	b.link("worker-a", conn)
	b.make("run-a", 1, "worker-a")
	ctx := context.Background()
	files := &home.Config{UID: 1000, GID: 1000, Shares: []home.Share{{Source: "/srv/home"}}}
	serve := func(spec string) error { return b.current().Serve(ctx, "run-a", 1, spec, files, nil) }
	// What is on disk when the home's start never answered is what a
	// start that failed leaves.
	b.homes.fail = errors.New("the controller stopped here")
	if err := serve(specOf("run-a", 1)); err == nil {
		t.Fatal("served with a home that did not start")
	}
	b.homes.fail = nil
	b.homes.took()
	b.restart(t)
	if r, ok := b.servedRoute(); !ok || !r.Stopped {
		t.Fatalf("after the restart the route is %+v, %v; want it stored and serving nothing", r, ok)
	}
	nc := &refusedStream{extra: streamTarget(t, "run-a", 1, home.Port)}
	b.current().Stream(ctx, conn, nc)
	if nc.accepted {
		t.Fatal("a stream was carried to a home that never started")
	}
	if err := serve("sum of another spec"); err == nil {
		t.Fatal("another spec was served on the unfinished route")
	}
	if took := b.homes.took(); len(took) != 0 {
		t.Fatalf("a refused Serve touched the home's unit: %v", took)
	}
	if err := serve(specOf("run-a", 1)); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(b.homes.took(), "; "), "stop run-a; start run-a uid 1000 shares 1"; got != want {
		t.Fatalf("the same Serve after the restart: %q; want %q", got, want)
	}
	if r, ok := b.servedRoute(); !ok || r.Stopped {
		t.Fatalf("the route is %+v, %v; want it served", r, ok)
	}
	b.restart(t)
	if r, ok := b.servedRoute(); !ok || r.Stopped {
		t.Fatalf("after another restart the route is %+v, %v; want it served", r, ok)
	}
}

// A Serve that arrives late for an earlier generation, or for one the
// session's record no longer names, changes nothing of what is served.
func TestWorkerServeNeverGoesBackAGeneration(t *testing.T) {
	t.Parallel()
	b := newStreamBench(t)
	b.link("worker-a", &streamTestConn{name: "worker-a"})
	b.link("worker-b", &streamTestConn{name: "worker-b"})
	b.make("run-a", 1, "worker-a")
	b.make("run-a", 2, "worker-b")
	ctx := context.Background()
	ports := map[uint32]string{1025: "/srv/coord/run-a/coord3.sock"}
	b.serve(t, "run-a", 2, ports)
	first, _ := b.servedRoute()
	stored, err := os.ReadFile(filepath.Join(b.dataDir, "routes", "run-a.json"))
	if err != nil {
		t.Fatal(err)
	}
	b.homes.took()
	unchanged := func(what string) {
		t.Helper()
		now, ok := b.servedRoute()
		after, readErr := os.ReadFile(filepath.Join(b.dataDir, "routes", "run-a.json"))
		if !ok || !now.serves(first) || now.Stopped || readErr != nil || string(after) != string(stored) || len(b.homes.took()) != 0 {
			t.Fatalf("%s changed what is served: %+v, stored %s, %v", what, now, after, readErr)
		}
	}
	if err = b.streams.Serve(ctx, "run-a", 1, specOf("run-a", 1), &home.Config{UID: 1000, GID: 1000}, ports); err == nil {
		t.Fatal("an earlier generation was served over a later one")
	}
	unchanged("a late Serve of an earlier generation")

	b.make("run-a", 3, "worker-a")
	b.mu.Lock()
	b.rows["run-a"] = 2
	b.mu.Unlock()
	if err = b.streams.Serve(ctx, "run-a", 3, specOf("run-a", 3), &home.Config{UID: 1000, GID: 1000}, ports); err == nil {
		t.Fatal("a generation the session's record does not name was served")
	}
	unchanged("a Serve of a generation the record does not name")
}
