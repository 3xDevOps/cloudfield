package localgw

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/testhome"
)

// A phone that slept or changed networks leaves the gateway's connection
// open and silent. The keepalive must drop it so the call waiting on it
// redials over the network that works now, instead of waiting for an answer
// that never comes.
func TestSSHBackendRedialsASilentConnection(t *testing.T) {
	shortenKeepalive(t, 100*time.Millisecond, 200*time.Millisecond)
	home := testhome.Isolate(t)
	server := listen(t)
	connections := serveControl(t, server, nil)
	path := newSilencer(t, server.Addr().String(), 0)
	b := NewSSHBackend(cli.Config{Addr: path.addr(), KnownHosts: filepath.Join(home, "known_hosts")})
	t.Cleanup(func() { _ = b.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, perr := b.Call(ctx, protocol.MethodServerInfo, nil); perr != nil {
		t.Fatal(perr)
	}
	path.silence()
	start := time.Now()
	if _, perr := b.Call(ctx, protocol.MethodServerInfo, nil); perr != nil {
		t.Fatalf("call on a silent connection = %v after %v, want it answered over a new one", perr, time.Since(start))
	}
	if elapsed := time.Since(start); elapsed > (keepaliveCount+1)*keepaliveInterval+time.Second {
		t.Fatalf("silent connection dropped after %v, want within %d keepalive intervals", elapsed, keepaliveCount+1)
	}
	if got := connections.Load(); got != 2 {
		t.Fatalf("server accepted %d connections, want 2", got)
	}
}

// A weak mobile link queues the keepalive reply behind the data already in
// flight. A transfer that keeps the connection busy for many keepalive
// intervals must survive: its bytes prove the connection alive.
func TestSSHBackendKeepsASlowBusyConnection(t *testing.T) {
	shortenKeepalive(t, 100*time.Millisecond, 200*time.Millisecond)
	home := testhome.Isolate(t)
	server := listen(t)
	payload := strings.Repeat("a", 1<<20)
	connections := serveControl(t, server, func(method string) json.RawMessage {
		if method != protocol.MethodHomeDownload {
			return json.RawMessage(`{}`)
		}
		return json.RawMessage(`{"data":"` + payload + `"}`)
	})
	path := newSilencer(t, server.Addr().String(), 12*time.Millisecond)
	b := NewSSHBackend(cli.Config{Addr: path.addr(), KnownHosts: filepath.Join(home, "known_hosts")})
	t.Cleanup(func() { _ = b.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := time.Now()
	result, perr := b.Call(ctx, protocol.MethodHomeDownload, nil)
	if perr != nil {
		t.Fatalf("download over a slow link = %v after %v, want it delivered", perr, time.Since(start))
	}
	if len(result) < len(payload) {
		t.Fatalf("download returned %d bytes, want at least %d", len(result), len(payload))
	}
	if elapsed := time.Since(start); elapsed < 10*keepaliveInterval {
		t.Fatalf("download took %v, want the link slow enough to span many keepalive intervals", elapsed)
	}
	if got := connections.Load(); got != 1 {
		t.Fatalf("server accepted %d connections, want the first kept", got)
	}
}

// A server starved on a saturated host stops answering keepalives for a
// while and then catches up. Its connection must survive, since dropping it
// ends every stream it carries.
func TestSSHBackendKeepsAStalledServer(t *testing.T) {
	shortenKeepalive(t, 150*time.Millisecond, 300*time.Millisecond)
	home := testhome.Isolate(t)
	server := listen(t)
	connections := serveControl(t, server, nil)
	path := newSilencer(t, server.Addr().String(), 0)
	b := NewSSHBackend(cli.Config{Addr: path.addr(), KnownHosts: filepath.Join(home, "known_hosts")})
	t.Cleanup(func() { _ = b.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, perr := b.Call(ctx, protocol.MethodServerInfo, nil); perr != nil {
		t.Fatal(perr)
	}
	path.hold.Lock()
	time.AfterFunc(5*keepaliveInterval, path.hold.Unlock)
	time.Sleep(5 * keepaliveInterval)
	if _, perr := b.Call(ctx, protocol.MethodServerInfo, nil); perr != nil {
		t.Fatalf("call after a stall = %v, want it answered", perr)
	}
	if got := connections.Load(); got != 1 {
		t.Fatalf("server accepted %d connections, want the stalled one kept", got)
	}
}

// A stream open that failed because its request was cancelled returns at
// once and keeps the shared connection, instead of waiting out a keepalive
// probe on a server that may be slow to answer.
func TestStreamReturnsACancelledOpenWithoutProbing(t *testing.T) {
	shortenKeepalive(t, time.Minute, time.Minute)
	home := testhome.Isolate(t)
	server := listen(t)
	serveControl(t, server, nil)
	path := newSilencer(t, server.Addr().String(), 0)
	b := NewSSHBackend(cli.Config{Addr: path.addr(), KnownHosts: filepath.Join(home, "known_hosts")}).(*sshBackend)
	t.Cleanup(func() { _ = b.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conn, _, err := b.live(ctx)
	if err != nil {
		t.Fatal(err)
	}
	path.silence()
	within(t, "a cancelled stream open", 5*time.Second, func() {
		_, err := stream(ctx, b, func(*cli.Conn) (struct{}, error) {
			cancel()
			return struct{}{}, ctx.Err()
		})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled stream open = %v, want context.Canceled", err)
		}
	})
	b.mu.Lock()
	cached := b.conn
	b.mu.Unlock()
	if cached != conn {
		t.Fatal("a cancelled stream open dropped the shared connection")
	}
}

// A call cancelled on a connection that has ended still drops it, so the
// next call redials instead of failing on the dead one.
func TestSSHBackendDropsAnEndedConnectionOnACancelledCall(t *testing.T) {
	shortenKeepalive(t, time.Minute, time.Minute)
	home := testhome.Isolate(t)
	server := listen(t)
	signer, err := ssh.NewSignerFromKey(testhome.Ed25519Key(t))
	if err != nil {
		t.Fatal(err)
	}
	serverConfig := &ssh.ServerConfig{NoClientAuth: true}
	serverConfig.AddHostKey(signer)
	endServer := make(chan struct{})
	go func() {
		raw, aerr := server.Accept()
		if aerr != nil {
			return
		}
		conn, _, reqs, serr := ssh.NewServerConn(raw, serverConfig)
		if serr != nil {
			return
		}
		go ssh.DiscardRequests(reqs)
		<-endServer
		_ = conn.Close()
	}()
	b := NewSSHBackend(cli.Config{Addr: server.Addr().String(), KnownHosts: filepath.Join(home, "known_hosts")}).(*sshBackend)
	t.Cleanup(func() { _ = b.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := b.live(ctx)
	if err != nil {
		t.Fatal(err)
	}
	close(endServer)
	for {
		_, err = conn.ControlContext(ctx)
		if err != nil && strings.Contains(err.Error(), "the connection ended") {
			break
		}
		if ctx.Err() != nil {
			t.Fatalf("the client did not see the connection end within 10s: %v", err)
		}
	}

	gone, stop := context.WithCancel(ctx)
	stop()
	_, err = b.callOnce(gone, protocol.MethodServerInfo, nil, false)
	b.mu.Lock()
	cached := b.conn
	b.mu.Unlock()
	if cached == conn {
		t.Fatalf("a cancelled call on an ended connection (%v) kept the connection", err)
	}
}

// A transport can return context.Canceled when its connection closes under
// a request that was not cancelled; only the request's own context ending
// counts as a cancel, so that failure drops the connection.
func TestOwnCancelNeedsTheRequestsOwnContext(t *testing.T) {
	live := context.Background()
	gone, stop := context.WithCancel(live)
	stop()
	expired, expire := context.WithTimeout(live, time.Nanosecond)
	defer expire()
	<-expired.Done()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{"transport cancel under a live request", live, context.Canceled, false},
		{"transport deadline under a live request", live, context.DeadlineExceeded, false},
		{"request cancelled", gone, context.Canceled, true},
		{"request cancelled, wrapped", gone, fmt.Errorf("cli: subsystem: %w", context.Canceled), true},
		{"request expired", expired, context.DeadlineExceeded, true},
		{"request cancelled, connection ended", gone, io.EOF, false},
	} {
		if got := ownCancel(tc.ctx, tc.err); got != tc.want {
			t.Errorf("%s: ownCancel = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A call whose connection went silent after the request left may have
// reached the server. One unsafe to repeat fails without a replay, since a
// replayed run.launch starts a second run; a read is answered over a new
// connection.
func TestSSHBackendReplaysOnlySafeCallsLostOnASilentConnection(t *testing.T) {
	for _, tc := range []struct {
		method    string
		wantCalls int32
	}{
		{method: protocol.MethodRunLaunch, wantCalls: 1},
		{method: protocol.MethodRunCleanupDelete, wantCalls: 1},
		{method: protocol.MethodRunList, wantCalls: 2},
	} {
		t.Run(tc.method, func(t *testing.T) {
			shortenKeepalive(t, 100*time.Millisecond, 200*time.Millisecond)
			home := testhome.Isolate(t)
			server := listen(t)
			var path *silencer
			var calls atomic.Int32
			serveControl(t, server, func(method string) json.RawMessage {
				if method != tc.method {
					return json.RawMessage(`{}`)
				}
				if calls.Add(1) > 1 {
					return json.RawMessage(`{}`)
				}
				path.silence()
				return nil
			})
			path = newSilencer(t, server.Addr().String(), 0)
			b := NewSSHBackend(cli.Config{Addr: path.addr(), KnownHosts: filepath.Join(home, "known_hosts")})
			t.Cleanup(func() { _ = b.Close() })

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, perr := b.Call(ctx, tc.method, nil)
			if tc.wantCalls == 1 {
				if perr == nil || perr.Code != protocol.CodeUnavailable || !strings.Contains(perr.Message, "stopped answering keepalives") {
					t.Fatalf("%s on a connection gone silent = %v, want unavailable without a replay", tc.method, perr)
				}
			} else if perr != nil {
				t.Fatalf("%s on a connection gone silent = %v, want it answered over a new one", tc.method, perr)
			}
			if got := calls.Load(); got != tc.wantCalls {
				t.Fatalf("server received %d %s calls, want %d", got, tc.method, tc.wantCalls)
			}
		})
	}
}

// A server handler that does not answer within the call's bound fails that
// call alone. The connection stays up, so a call already in flight on it is
// answered without a replay and nothing redials.
func TestSSHBackendSlowCallFailsAlone(t *testing.T) {
	oldTimeout := callTimeout
	callTimeout = 500 * time.Millisecond
	t.Cleanup(func() { callTimeout = oldTimeout })
	home := testhome.Isolate(t)
	server := listen(t)
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	releaseAll := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseAll)
	var disks, downloads atomic.Int32
	connections := serveControl(t, server, func(method string) json.RawMessage {
		switch method {
		case protocol.MethodServerDisk:
			disks.Add(1)
		case protocol.MethodHomeDownload:
			downloads.Add(1)
		default:
			return json.RawMessage(`{}`)
		}
		started <- struct{}{}
		<-release
		if method == protocol.MethodServerDisk {
			return nil
		}
		return json.RawMessage(`{}`)
	})
	b := NewSSHBackend(cli.Config{Addr: server.Addr().String(), KnownHosts: filepath.Join(home, "known_hosts")})
	t.Cleanup(func() { _ = b.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	disk := make(chan *protocol.Error, 1)
	download := make(chan *protocol.Error, 1)
	go func() {
		_, perr := b.Call(ctx, protocol.MethodServerDisk, nil)
		disk <- perr
	}()
	go func() {
		_, perr := b.Call(ctx, protocol.MethodHomeDownload, nil)
		download <- perr
	}()
	for range 2 {
		select {
		case <-started:
		case perr := <-disk:
			t.Fatalf("server.disk ended before its handler started: %v", perr)
		case perr := <-download:
			t.Fatalf("home.download ended before its handler started: %v", perr)
		case <-ctx.Done():
			t.Fatal("the handlers did not start within 10s")
		}
	}

	perr := <-disk
	releaseAll()
	if want := "server did not answer server.disk within 500ms"; perr == nil || perr.Code != protocol.CodeUnavailable || perr.Message != want {
		t.Fatalf("server.disk past its bound = %v, want unavailable %q", perr, want)
	}
	if perr := <-download; perr != nil {
		t.Fatalf("home.download in flight beside the slow call = %v, want it answered", perr)
	}
	if got := disks.Load(); got != 1 {
		t.Fatalf("server received %d server.disk calls, want 1", got)
	}
	if got := downloads.Load(); got != 1 {
		t.Fatalf("server received %d home.download calls, want 1", got)
	}
	if got := connections.Load(); got != 1 {
		t.Fatalf("server accepted %d connections, want 1", got)
	}
}

// agent.login.result waits while a sign-in's terminal opens, its container
// starts and the member signs in, and assistant.reset waits for the
// Assistant's turn to save to memory, so each is answered past callTimeout.
func TestSSHBackendWaitsOutALongCall(t *testing.T) {
	for method, want := range map[string]time.Duration{
		protocol.MethodAgentLoginResult: protocol.AgentLoginSignInOpenWithin + protocol.AgentLoginSignInProvision + protocol.AgentLoginSignInTimeout,
		protocol.MethodAssistantReset:   protocol.AssistantMemoryFlushTimeout,
	} {
		t.Run(method, func(t *testing.T) {
			oldTimeout := callTimeout
			callTimeout = 200 * time.Millisecond
			t.Cleanup(func() { callTimeout = oldTimeout })
			if bound := callBound(method); bound <= want {
				t.Fatalf("%s bound = %v, want more than %v", method, bound, want)
			}
			home := testhome.Isolate(t)
			server := listen(t)
			serveControl(t, server, func(m string) json.RawMessage {
				if m == method {
					time.Sleep(3 * callTimeout)
				}
				return json.RawMessage(`{}`)
			})
			b := NewSSHBackend(cli.Config{Addr: server.Addr().String(), KnownHosts: filepath.Join(home, "known_hosts")})
			t.Cleanup(func() { _ = b.Close() })

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if _, perr := b.Call(ctx, method, nil); perr != nil {
				t.Fatalf("%s answered after %v = %v, want its answer", method, 3*callTimeout, perr)
			}
		})
	}
}

// A config reload relinks to the same server while a request waits on a
// dial; the request follows the new config instead of failing.
func TestSSHBackendRequestFollowsARelinkDuringADial(t *testing.T) {
	home := testhome.Isolate(t)
	stuck := listen(t)
	go func() {
		for {
			conn, err := stuck.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()
	server := listen(t)
	serveControl(t, server, nil)
	knownHosts := filepath.Join(home, "known_hosts")
	b := NewSSHBackend(cli.Config{Addr: stuck.Addr().String(), KnownHosts: knownHosts})
	t.Cleanup(func() { _ = b.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	answered := make(chan *protocol.Error, 1)
	go func() {
		_, perr := b.Call(ctx, protocol.MethodServerInfo, nil)
		answered <- perr
	}()
	time.Sleep(100 * time.Millisecond)
	b.Relink(cli.Config{Addr: server.Addr().String(), KnownHosts: knownHosts}, nil)
	if perr := <-answered; perr != nil {
		t.Fatalf("call waiting on a dial a relink abandoned = %v, want it answered over the new config", perr)
	}
}

// A dial in progress holds no lock: Relink and Close return at once, a
// request whose context ends stops waiting, and concurrent requests share
// the one dial instead of queueing a dial each.
func TestSSHBackendDialBlocksNothing(t *testing.T) {
	home := testhome.Isolate(t)
	ln := listen(t)
	var accepted atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			// Never speaks SSH, so the handshake waits.
			accepted.Add(1)
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()
	b := NewSSHBackend(cli.Config{Addr: ln.Addr().String(), KnownHosts: filepath.Join(home, "known_hosts")})

	var waiting sync.WaitGroup
	for range 3 {
		waiting.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			_, perr := b.Call(ctx, protocol.MethodServerInfo, nil)
			if perr == nil || perr.Message != "request cancelled" {
				t.Errorf("call during a stuck dial = %v, want request cancelled", perr)
			}
		})
	}
	within(t, "calls during a stuck dial", 5*time.Second, waiting.Wait)
	within(t, "the shared dial to connect", 5*time.Second, func() {
		for accepted.Load() == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	})
	if got := accepted.Load(); got != 1 {
		t.Fatalf("server accepted %d connections, want 1 shared dial", got)
	}
	within(t, "Relink during a stuck dial", time.Second, func() { b.Relink(cli.Config{Addr: closedAddr(t)}, nil) })
	within(t, "Close during a stuck dial", time.Second, func() { _ = b.Close() })
}

func within(t *testing.T, what string, limit time.Duration, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		f()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("%s took longer than %v", what, limit)
	}
}

func shortenKeepalive(t *testing.T, interval, timeout time.Duration) {
	oldInterval, oldTimeout := keepaliveInterval, keepaliveTimeout
	keepaliveInterval, keepaliveTimeout = interval, timeout
	t.Cleanup(func() { keepaliveInterval, keepaliveTimeout = oldInterval, oldTimeout })
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

// serveControl serves SSH on ln, answering keepalives and each control
// call with the result answer gives, none for a nil one; a nil answer
// gives every call an empty result. It counts the connections it accepts.
func serveControl(t *testing.T, ln net.Listener, answer func(method string) json.RawMessage) *atomic.Int32 {
	t.Helper()
	connections, _ := serveControlChannels(t, ln, answer, false)
	return connections
}

// serveControlChannels is serveControl counting the control channels too.
// Like the server, a channel answers call after call; with oneCall it ends
// after its first answer, as a channel the server gave up on does.
func serveControlChannels(t *testing.T, ln net.Listener, answer func(method string) json.RawMessage, oneCall bool) (connections, channels *atomic.Int32) {
	t.Helper()
	signer, err := ssh.NewSignerFromKey(testhome.Ed25519Key(t))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	connections, channels = new(atomic.Int32), new(atomic.Int32)
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = raw.Close() }()
				conn, incomings, requests, err := ssh.NewServerConn(raw, cfg)
				if err != nil {
					return
				}
				connections.Add(1)
				defer func() { _ = conn.Close() }()
				go func() {
					for req := range requests {
						_ = req.Reply(req.Type == "keepalive@openssh.com", nil)
					}
				}()
				for incoming := range incomings {
					channel, requests, err := incoming.Accept()
					if err != nil {
						return
					}
					go func() {
						defer func() { _ = channel.Close() }()
						for request := range requests {
							_ = request.Reply(request.Type == "subsystem", nil)
							if request.Type != "subsystem" {
								continue
							}
							go ssh.DiscardRequests(requests)
							channels.Add(1)
							decoder := json.NewDecoder(channel)
							for {
								var rpc protocol.Request
								if decoder.Decode(&rpc) != nil {
									return
								}
								result := json.RawMessage(`{}`)
								if answer != nil {
									result = answer(rpc.Method)
								}
								if result == nil {
									return
								}
								_ = json.NewEncoder(channel).Encode(protocol.Response{JSONRPC: "2.0", ID: rpc.ID, Result: result})
								if oneCall {
									return
								}
							}
						}
					}()
				}
			}()
		}
	}()
	return connections, channels
}

// silencer relays TCP to target, pausing pace after each 4 KiB toward the
// client when pace is set, as a weak mobile link does. silence stops every
// connection open so far from carrying anything, without closing it, as a
// network that went away does; connections opened later work. Holding hold
// keeps every byte back until it is released, as a starved server does.
type silencer struct {
	ln     net.Listener
	mu     sync.Mutex
	silent chan struct{}
	hold   sync.RWMutex
}

func newSilencer(t *testing.T, target string, pace time.Duration) *silencer {
	t.Helper()
	s := &silencer{ln: listen(t), silent: make(chan struct{})}
	go func() {
		for {
			client, err := s.ln.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp", target)
			if err != nil {
				_ = client.Close()
				continue
			}
			t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
			s.mu.Lock()
			silent := s.silent
			s.mu.Unlock()
			go relay(server, client, silent, 0, &s.hold)
			go relay(client, server, silent, pace, &s.hold)
		}
	}()
	return s
}

func (s *silencer) addr() string { return s.ln.Addr().String() }

func (s *silencer) silence() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.silent)
	s.silent = make(chan struct{})
}

func relay(dst io.Writer, src io.Reader, silent <-chan struct{}, pace time.Duration, hold *sync.RWMutex) {
	buf := make([]byte, 32<<10)
	if pace > 0 {
		buf = buf[:4<<10]
	}
	for {
		time.Sleep(pace)
		n, err := src.Read(buf)
		select {
		case <-silent:
			return
		default:
		}
		if n > 0 {
			hold.RLock()
			_, werr := dst.Write(buf[:n])
			hold.RUnlock()
			if werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func TestRemovingAMachineAllowsTimeForTheLastSave(t *testing.T) {
	if bound := callBound(protocol.MethodHostRemove); bound <= 2*time.Minute {
		t.Fatalf("host.remove has %v for a two-minute final save", bound)
	}
}
