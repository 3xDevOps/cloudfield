package syncd

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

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

// serveEvents runs a one-connection SSH server that accepts a session
// channel and any subsystem request, which is all connect needs. It
// returns the address and a known_hosts file already trusting the host.
func serveEvents(t *testing.T, cfg *ssh.ServerConfig) (addr, knownHosts string) {
	t.Helper()
	host := testhome.WriteSSHKey(t, filepath.Join(t.TempDir(), "host_key"), testhome.Ed25519Key(t), "")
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
		go ssh.DiscardRequests(reqs)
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
