package cli

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestSessionStreamSurfacesRemoteExitFailureAfterOutput(t *testing.T) {
	wantErr := errors.New("remote process exited with status 1")
	waitCalls := 0
	stream := &sessionStream{
		Reader: strings.NewReader("setup failed\n"),
		wait: func() error {
			waitCalls++
			return wantErr
		},
	}
	body, err := io.ReadAll(stream)
	if string(body) != "setup failed\n" {
		t.Fatalf("body = %q", body)
	}
	if !errors.Is(err, wantErr) {
		t.Fatalf("read error = %v, want %v", err, wantErr)
	}
	if _, err := stream.Read(make([]byte, 1)); !errors.Is(err, wantErr) {
		t.Fatalf("second read error = %v, want %v", err, wantErr)
	}
	if waitCalls != 1 {
		t.Fatalf("wait calls = %d, want 1", waitCalls)
	}
}

func TestSessionStreamKeepsEOFAfterSuccessfulRemoteExit(t *testing.T) {
	waitCalls := 0
	stream := &sessionStream{
		Reader: strings.NewReader("setup complete\n"),
		wait: func() error {
			waitCalls++
			return nil
		},
	}
	body, err := io.ReadAll(stream)
	if err != nil {
		t.Fatalf("read error = %v, want nil", err)
	}
	if string(body) != "setup complete\n" {
		t.Fatalf("body = %q", body)
	}
	if _, err := stream.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("second read error = %v, want EOF", err)
	}
	if waitCalls != 1 {
		t.Fatalf("wait calls = %d, want 1", waitCalls)
	}
}

func TestSessionStreamCloseWriteLeavesRemoteOutputReadable(t *testing.T) {
	stdin := &trackingWriteCloser{}
	waitCalls := 0
	stream := &sessionStream{
		Reader: strings.NewReader("remote complete\n"),
		stdin:  stdin,
		wait: func() error {
			waitCalls++
			return nil
		},
	}

	if err := stream.CloseWrite(); err != nil {
		t.Fatalf("close write: %v", err)
	}
	body, err := io.ReadAll(stream)
	if err != nil {
		t.Fatalf("read error = %v, want nil", err)
	}
	if string(body) != "remote complete\n" {
		t.Fatalf("body = %q", body)
	}
	if stdin.closeCalls != 1 {
		t.Fatalf("stdin close calls = %d, want 1", stdin.closeCalls)
	}
	if waitCalls != 1 {
		t.Fatalf("wait calls = %d, want 1", waitCalls)
	}
}

type trackingWriteCloser struct {
	closeCalls int
}

func (w *trackingWriteCloser) Write(p []byte) (int, error) {
	return len(p), nil
}

func (w *trackingWriteCloser) Close() error {
	w.closeCalls++
	return nil
}
func TestAttachResponseKeepsAckErrorAndLeftoverBytes(t *testing.T) {
	stream := &sessionStream{
		Reader: strings.NewReader(`{"ok":false,"code":-32000,"error":"attach denied"}` + "\n" + "terminal output"),
		stdin:  &trackingWriteCloser{},
	}
	var ack protocol.AttachResponse
	out, err := readAck(stream, &ack)
	if err != nil {
		t.Fatalf("readAck: %v", err)
	}
	if ack.OK || ack.Code != -32000 || ack.Error != "attach denied" {
		t.Fatalf("ack = %+v", ack)
	}
	body, err := io.ReadAll(out)
	if err != nil {
		t.Fatalf("read leftover: %v", err)
	}
	if string(body) != "terminal output" {
		t.Fatalf("leftover = %q, want terminal output", body)
	}
}

func TestAttachResponseKeepsExpiredPrefixAndExactReplay(t *testing.T) {
	const retained = "\x1b[31mretained\r\n世界\x00"
	stream := &sessionStream{
		Reader: strings.NewReader(`{"ok":true,"truncated_before":true}` + "\n" + retained),
		stdin:  &trackingWriteCloser{},
	}
	var ack protocol.AttachResponse
	out, err := readAck(stream, &ack)
	if err != nil {
		t.Fatal(err)
	}
	if !ack.OK || !ack.TruncatedBefore {
		t.Fatalf("retained replay ack = %+v", ack)
	}
	body, err := io.ReadAll(out)
	if err != nil || string(body) != retained {
		t.Fatalf("retained replay = %q, err=%v", body, err)
	}
}

func TestTerminalResponseKeepsAckErrorAndLeftoverBytes(t *testing.T) {
	stream := &sessionStream{
		Reader: strings.NewReader(`{"ok":true,"tab":"main","cols":80,"rows":24}` + "\n" + "terminal output"),
		stdin:  &trackingWriteCloser{},
	}
	var ack protocol.TerminalResponse
	out, err := readAck(stream, &ack)
	if err != nil {
		t.Fatalf("readAck: %v", err)
	}
	if !ack.OK || ack.Tab != "main" || ack.Cols != 80 || ack.Rows != 24 {
		t.Fatalf("ack = %+v", ack)
	}
	body, err := io.ReadAll(out)
	if err != nil {
		t.Fatalf("read leftover: %v", err)
	}
	if string(body) != "terminal output" {
		t.Fatalf("leftover = %q, want terminal output", body)
	}
}

func TestForwardOpensDirectTCPIPChannel(t *testing.T) {
	_, hostSigner, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(hostSigner)
	if err != nil {
		t.Fatal(err)
	}
	serverConfig := &ssh.ServerConfig{NoClientAuth: true}
	serverConfig.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	payloads := make(chan struct {
		host     string
		port     uint32
		origHost string
		origPort uint32
	}, 1)
	go func() {
		raw, aerr := listener.Accept()
		if aerr != nil {
			return
		}
		conn, chans, reqs, serr := ssh.NewServerConn(raw, serverConfig)
		if serr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		go ssh.DiscardRequests(reqs)
		for newCh := range chans {
			var payload struct {
				DestHost string
				DestPort uint32
				OrigHost string
				OrigPort uint32
			}
			_ = ssh.Unmarshal(newCh.ExtraData(), &payload)
			payloads <- struct {
				host     string
				port     uint32
				origHost string
				origPort uint32
			}{payload.DestHost, payload.DestPort, payload.OrigHost, payload.OrigPort}
			ch, requests, cerr := newCh.Accept()
			if cerr != nil {
				return
			}
			go ssh.DiscardRequests(requests)
			go func() {
				_, _ = io.Copy(ch, ch)
				_ = ch.Close()
			}()
		}
	}()
	client, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	stream, err := (&Conn{client: client}).Forward("run:run_1", 1455)
	if err != nil {
		t.Fatalf("Forward: %v", err)
	}
	defer func() { _ = stream.Close() }()
	select {
	case payload := <-payloads:
		if payload.host != "run:run_1" || payload.port != 1455 ||
			payload.origHost != "127.0.0.1" || payload.origPort != 0 {
			t.Fatalf("payload = %#v", payload)
		}
	case <-time.After(time.Second):
		t.Fatal("server did not receive direct-tcpip payload")
	}
	if _, err := stream.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	body := make([]byte, len("hello"))
	if _, err := io.ReadFull(stream, body); err != nil {
		t.Fatal(err)
	}
	if string(body) != "hello" {
		t.Fatalf("echo = %q", body)
	}
}

// serveStreamThenEnd acknowledges one subsystem with ack, sends "bye\n",
// and once end is closed either ends the channel the way sshd does
// (exit-status 0 when status, then a close) or resets the TCP connection.
func serveStreamThenEnd(t *testing.T, host ssh.Signer, ack any, status, reset bool, end <-chan struct{}) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(host)
	go func() {
		raw, aerr := listener.Accept()
		if aerr != nil {
			return
		}
		defer func() { _ = raw.Close() }()
		conn, chans, reqs, serr := ssh.NewServerConn(raw, config)
		if serr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		go ssh.DiscardRequests(reqs)
		nc, ok := <-chans
		if !ok {
			return
		}
		ch, requests, cerr := nc.Accept()
		if cerr != nil {
			return
		}
		for req := range requests {
			_ = req.Reply(true, nil)
			if req.Type == "subsystem" {
				break
			}
		}
		go ssh.DiscardRequests(requests)
		if _, rerr := protocol.ReadLine(bufio.NewReader(ch)); rerr != nil {
			return
		}
		line, _ := json.Marshal(ack)
		_, _ = ch.Write(append(line, "\nbye\n"...))
		<-end
		if reset {
			_ = raw.(*net.TCPConn).SetLinger(0)
			_ = raw.Close()
			return
		}
		if status {
			_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
		}
		_ = ch.Close()
	}()
	return listener.Addr().String()
}

// Attach and terminal servers end every acknowledged session with an exit
// status, so one that ends without it lost its connection. The run-ssh
// tunnel never sends one, so it ends cleanly either way.
func TestStreamEndsWithAnErrorOnlyWhenAPromisedExitStatusIsMissing(t *testing.T) {
	disableAgent(t)
	host := newHostKey(t)
	for _, tc := range []struct {
		name   string
		ack    any
		status bool
		open   func(*Conn) (io.ReadWriteCloser, error)
	}{
		{
			name: "attach", ack: protocol.AttachResponse{OK: true}, status: true,
			open: func(c *Conn) (io.ReadWriteCloser, error) {
				s, _, err := c.AttachStream(protocol.AttachRequest{RunID: "run-gejd5cbk74", Cols: 80, Rows: 24})
				return s, err
			},
		},
		{
			name: "terminal", ack: protocol.TerminalResponse{OK: true}, status: true,
			open: func(c *Conn) (io.ReadWriteCloser, error) {
				s, _, err := c.TerminalStream(protocol.TerminalRequest{Cols: 80, Rows: 24})
				return s, err
			},
		},
		{
			name: "ssh tunnel", ack: protocol.RunSSHResponse{OK: true, HostKey: string(ssh.MarshalAuthorizedKey(host.PublicKey()))},
			open: func(c *Conn) (io.ReadWriteCloser, error) {
				s, _, err := c.RunSSH("run-gejd5cbk74")
				return s, err
			},
		},
	} {
		for _, reset := range []bool{false, true} {
			name := tc.name + " closed"
			if reset {
				name = tc.name + " reset"
			}
			t.Run(name, func(t *testing.T) {
				end := make(chan struct{})
				dir := t.TempDir()
				conn, err := Dial(Config{
					Addr: serveStreamThenEnd(t, host, tc.ack, tc.status, reset, end),
					Key:  filepath.Join(dir, "missing-key"), KnownHosts: filepath.Join(dir, "known_hosts"),
				})
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = conn.Close() }()
				stream, err := tc.open(conn)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = stream.Close() }()
				close(end)
				body, err := io.ReadAll(stream)
				if string(body) != "bye\n" {
					t.Errorf("output = %q, want the server's", body)
				}
				var want error
				if reset && tc.status {
					want = errNoExitStatus
				}
				if !errors.Is(err, want) {
					t.Fatalf("stream ended with %v, want %v", err, want)
				}
			})
		}
	}
}

// unansweredOpen is a connection whose channel opens are never answered,
// as x/crypto leaves one it sends just after its reader found the
// connection ended.
type unansweredOpen struct {
	ssh.Conn
	opening chan struct{}
	release chan struct{}
}

func (c unansweredOpen) OpenChannel(string, []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	close(c.opening)
	<-c.release
	return nil, nil, errors.New("released at the end of the test")
}

// A channel open still waiting when the connection ends fails with that
// end instead of waiting for an answer that cannot come.
func TestChannelOpenEndsWithTheConnection(t *testing.T) {
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	serverConfig := &ssh.ServerConfig{NoClientAuth: true}
	serverConfig.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	endServer := make(chan struct{})
	go func() {
		raw, aerr := listener.Accept()
		if aerr != nil {
			return
		}
		conn, chans, reqs, serr := ssh.NewServerConn(raw, serverConfig)
		if serr != nil {
			return
		}
		go ssh.DiscardRequests(reqs)
		go func() {
			for nc := range chans {
				_ = nc.Reject(ssh.Prohibited, "no channels")
			}
		}()
		<-endServer
		_ = conn.Close()
	}()
	raw, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	cc, chans, reqs, err := ssh.NewClientConn(raw, listener.Addr().String(), &ssh.ClientConfig{HostKeyCallback: ssh.InsecureIgnoreHostKey()})
	if err != nil {
		t.Fatal(err)
	}
	stalled := unansweredOpen{Conn: cc, opening: make(chan struct{}), release: make(chan struct{})}
	defer close(stalled.release)
	conn := &Conn{client: ssh.NewClient(stalled, chans, reqs)}
	defer func() { _ = conn.Close() }()

	opened := make(chan error, 1)
	go func() {
		_, cerr := conn.Control()
		opened <- cerr
	}()
	select {
	case <-stalled.opening:
	case <-time.After(5 * time.Second):
		t.Fatal("Control sent no channel open within 5s")
	}
	close(endServer)
	select {
	case err = <-opened:
		if err == nil || !strings.Contains(err.Error(), "the connection ended") {
			t.Fatalf("Control on an ended connection = %v, want an error naming the end", err)
		}
		t.Logf("Control: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("Control still waiting 5s after the connection ended")
	}
}

// serveSilentSubsystem accepts one connection and one channel, then
// ignores that channel's subsystem request. asked closes when the request
// arrives and channelClosed when the client has closed the channel.
func serveSilentSubsystem(t *testing.T) (addr string, asked, channelClosed chan struct{}) {
	t.Helper()
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	serverConfig := &ssh.ServerConfig{NoClientAuth: true}
	serverConfig.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	asked = make(chan struct{})
	channelClosed = make(chan struct{})
	go func() {
		raw, aerr := listener.Accept()
		if aerr != nil {
			return
		}
		conn, chans, reqs, serr := ssh.NewServerConn(raw, serverConfig)
		if serr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		go func() {
			for req := range reqs {
				_ = req.Reply(true, nil)
			}
		}()
		nc, ok := <-chans
		if !ok {
			return
		}
		_, requests, cerr := nc.Accept()
		if cerr != nil {
			return
		}
		for req := range requests {
			if req.Type == "subsystem" {
				close(asked)
			}
		}
		close(channelClosed)
		_ = conn.Wait()
	}()
	return listener.Addr().String(), asked, channelClosed
}

// A request given up while the server has confirmed the channel but not
// yet answered its subsystem request returns at once with the cancel, and
// closes that channel only.
func TestSubsystemRequestEndsWithTheContext(t *testing.T) {
	addr, asked, channelClosed := serveSilentSubsystem(t)
	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{HostKeyCallback: ssh.InsecureIgnoreHostKey()})
	if err != nil {
		t.Fatal(err)
	}
	conn := &Conn{client: client}
	defer func() { _ = conn.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opened := make(chan error, 1)
	go func() {
		_, cerr := conn.ControlContext(ctx)
		opened <- cerr
	}()
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("the server got no subsystem request within 5s")
	}
	cancel()
	select {
	case err = <-opened:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ControlContext after a cancel = %v, want context.Canceled", err)
		}
		t.Logf("ControlContext: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("ControlContext still waiting 5s after its context was cancelled")
	}
	select {
	case <-channelClosed:
	case <-time.After(5 * time.Second):
		t.Fatal("the abandoned channel was not closed within 5s")
	}
	pingCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if err := conn.Ping(pingCtx); err != nil {
		t.Fatalf("connection after the abandoned channel: %v, want it open", err)
	}
}

// gatedConn blocks every Write once armed until release is closed, as a
// transport does while another channel's upload holds its writer.
type gatedConn struct {
	net.Conn
	armed   atomic.Bool
	release chan struct{}
}

func (g *gatedConn) Write(p []byte) (int, error) {
	if g.armed.Load() {
		<-g.release
	}
	return g.Conn.Write(p)
}

// Closing the abandoned channel writes to the transport. A cancel must not
// wait for a writer that another channel holds, and the channel still
// closes once the writer is free.
func TestSubsystemCancelDoesNotWaitForTheTransportWriter(t *testing.T) {
	addr, asked, channelClosed := serveSilentSubsystem(t)
	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	gate := &gatedConn{Conn: raw, release: make(chan struct{})}
	cc, chans, reqs, err := ssh.NewClientConn(gate, addr, &ssh.ClientConfig{HostKeyCallback: ssh.InsecureIgnoreHostKey()})
	if err != nil {
		t.Fatal(err)
	}
	conn := &Conn{client: ssh.NewClient(cc, chans, reqs)}
	var released sync.Once
	release := func() { released.Do(func() { close(gate.release) }) }
	defer func() {
		release()
		_ = conn.Close()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opened := make(chan error, 1)
	go func() {
		_, cerr := conn.ControlContext(ctx)
		opened <- cerr
	}()
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("the server got no subsystem request within 5s")
	}
	gate.armed.Store(true)
	cancel()
	select {
	case err = <-opened:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ControlContext after a cancel = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ControlContext still waiting 5s after its context was cancelled with the transport writer blocked")
	}
	release()
	select {
	case <-channelClosed:
	case <-time.After(5 * time.Second):
		t.Fatal("the abandoned channel was not closed within 5s of the writer being released")
	}
}
