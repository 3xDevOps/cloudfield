package syncd

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/3xDevOps/cloudfield/internal/testhome"
)

// A daemon linked by address offers no key: the server signs it in by
// the tailnet login it reads from the connection.
func TestConnectByAddressSignsInWithoutAKey(t *testing.T) {
	home := testhome.Isolate(t)
	addr, known := serveEvents(t, &ssh.ServerConfig{NoClientAuth: true})
	d, err := New(Config{Server: addr, RepoPath: home, KnownHostsPath: known})
	if err != nil {
		t.Fatal(err)
	}
	client, stream, err := d.connect(context.Background())
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	_ = stream.Close()
	_ = client.Close()
}

// A daemon the server does not sign in logs what the server said and how
// to sign in instead, not a bare "attempted methods [none]".
func TestConnectRefusedExplainsItself(t *testing.T) {
	home := testhome.Isolate(t)
	addr, known := serveEvents(t, &ssh.ServerConfig{
		NoClientAuth: true,
		NoClientAuthCallback: func(ssh.ConnMetadata) (*ssh.Permissions, error) {
			return nil, &ssh.BannerError{Err: errors.New("no tailnet"), Message: "tailnet identity unavailable\n"}
		},
		PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
			return nil, errors.New("no device")
		},
	})
	d, err := New(Config{Server: addr, RepoPath: home, KnownHostsPath: known})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = d.connect(context.Background())
	if err == nil {
		t.Fatal("connect succeeded without a sign-in")
	}
	for _, want := range []string{"server said:\n    tailnet identity unavailable", "signs in with your tailnet login alone", " login, then "} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
}

func TestKeepaliveClosesAConnectionThatNeverAnswers(t *testing.T) {
	home := testhome.Isolate(t)
	reqsReady := make(chan (<-chan *ssh.Request), 1)
	addr, known := serveEventsWith(t, &ssh.ServerConfig{NoClientAuth: true}, func(reqs <-chan *ssh.Request) {
		reqsReady <- reqs
	})
	d, err := New(Config{Server: addr, RepoPath: home, KnownHostsPath: known})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, stream, err := d.connect(ctx)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() {
		_ = stream.Close()
		_ = client.Close()
	}()
	reqs := <-reqsReady
	defer func() { go ssh.DiscardRequests(reqs) }()

	done := make(chan struct{})
	go func() {
		keepaliveLoop(ctx, client, 10*time.Millisecond, 40*time.Millisecond)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("keepalive loop did not return after the probe timed out")
	}
	wait := make(chan error, 1)
	go func() { wait <- client.Wait() }()
	select {
	case <-wait:
	case <-time.After(time.Second):
		t.Fatal("keepalive did not close the connection")
	}
}

func TestKeepaliveAcceptsARefusedGlobalRequest(t *testing.T) {
	home := testhome.Isolate(t)
	addr, known := serveEvents(t, &ssh.ServerConfig{NoClientAuth: true})
	d, err := New(Config{Server: addr, RepoPath: home, KnownHostsPath: known})
	if err != nil {
		t.Fatal(err)
	}
	client, stream, err := d.connect(t.Context())
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() {
		_ = stream.Close()
		_ = client.Close()
	}()
	if !keepaliveProbe(t.Context(), client, time.Second) {
		t.Fatal("a refused global request was treated as a dead connection")
	}
}

// serveEvents runs a one-connection SSH server that accepts a session
// channel and any subsystem request, which is all connect needs. It
// returns the address and a known_hosts file already trusting the host.
func serveEvents(t *testing.T, cfg *ssh.ServerConfig) (addr, knownHosts string) {
	t.Helper()
	return serveEventsWith(t, cfg, func(reqs <-chan *ssh.Request) { go ssh.DiscardRequests(reqs) })
}

// serveEventsWith is serveEvents with the server's global requests handed
// to onGlobals, so a test can withhold replies by not reading them.
func serveEventsWith(t *testing.T, cfg *ssh.ServerConfig, onGlobals func(<-chan *ssh.Request)) (addr, knownHosts string) {
	t.Helper()
	host, err := ssh.NewSignerFromKey(testhome.Ed25519Key(t))
	if err != nil {
		t.Fatal(err)
	}
	cfg.AddHostKey(host)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		serverConn, chans, reqs, hsErr := ssh.NewServerConn(conn, cfg)
		if hsErr != nil {
			return
		}
		defer func() { _ = serverConn.Close() }()
		onGlobals(reqs)
		for ch := range chans {
			channel, chanReqs, acceptErr := ch.Accept()
			if acceptErr != nil {
				continue
			}
			go func() {
				for r := range chanReqs {
					if r.WantReply {
						_ = r.Reply(true, nil)
					}
				}
			}()
			_ = channel
		}
	}()
	addr = listener.Addr().String()
	knownHosts = filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{addr}, host.PublicKey()) + "\n"
	if err := os.WriteFile(knownHosts, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	return addr, knownHosts
}
