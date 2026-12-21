package fleetsession

import (
	"crypto/ed25519"
	"net"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"
)

// controller serves one SSH connection with host as its host key, and
// answers every request on it. It returns the address to dial.
func controller(t *testing.T, host ed25519.PrivateKey) string {
	t.Helper()
	signer, err := ssh.NewSignerFromKey(host)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan struct{})
	go func() {
		defer close(served)
		raw, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = raw.Close() }()
		config := &ssh.ServerConfig{NoClientAuth: true}
		config.AddHostKey(signer)
		_, channels, requests, serveErr := ssh.NewServerConn(raw, config)
		if serveErr != nil {
			return
		}
		go func() {
			for channel := range channels {
				_ = channel.Reject(ssh.Prohibited, "this controller opens no channel")
			}
		}()
		ssh.DiscardRequests(requests)
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-served
	})
	return listener.Addr().String()
}

// An SSH connection exchanges keys again while it is used, and shows its
// host key each time. The link it opened goes on across that: the same key
// again ends nothing, and the connection still carries calls.
func TestAnOpenLinkGoesOnWhenItsConnectionExchangesKeysAgain(t *testing.T) {
	b := newBench(t)
	s := b.start()
	b.twoTeams(s)
	host := testKey(11)
	address := controller(t, host)

	d := s.Dial(target(t, s, teamA))
	var shown atomic.Int32
	raw, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	// The least the connection takes: it exchanges keys again every 256
	// bytes.
	client, channels, requests, err := ssh.NewClientConn(raw, address, &ssh.ClientConfig{
		Config: ssh.Config{RekeyThreshold: 256},
		User:   "worker",
		HostKeyCallback: func(name string, remote net.Addr, key ssh.PublicKey) error {
			shown.Add(1)
			return d.HostKey(name, remote, key)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(requests)
	go func() {
		for channel := range channels {
			_ = channel.Reject(ssh.Prohibited, "this worker opens no channel")
		}
	}()
	w := &wire{during: func() { _ = client.Close() }}
	l, err := d.Open(b.certificate(b.identity, teamA, 3, host), b.now, w.shut)
	if err != nil {
		t.Fatal(err)
	}

	within(t, "the calls across the key exchanges", func() {
		payload := make([]byte, 512)
		for call := range 16 {
			if _, _, callErr := client.SendRequest("call@cloudfield.test", true, payload); callErr != nil {
				t.Errorf("call %d on the connection of an open link, which showed its host key %d times: %v", call, shown.Load(), callErr)
				return
			}
		}
	})
	if shown.Load() < 2 {
		t.Fatalf("the connection showed its host key %d times: it did not exchange keys again", shown.Load())
	}
	shuts(t, "the connection that exchanged keys again", w, 0)
	keeps(t, s, 1)
	if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr != nil || team != teamA {
		t.Errorf("after the key exchanges a call on the link acts for %q, %v", team, teamErr)
	}

	// Another key on the same connection is refused, and so is the first
	// one after it: the connection no longer proves which controller it is.
	first, err := ssh.NewPublicKey(host.Public())
	if err != nil {
		t.Fatal(err)
	}
	other, err := ssh.NewPublicKey(testKey(12).Public())
	if err != nil {
		t.Fatal(err)
	}
	if err = d.HostKey("", nil, other); err == nil {
		t.Error("a connection with an open link showed another host key")
	}
	if err = d.HostKey("", nil, first); err == nil {
		t.Error("a connection that showed another host key showed its first again")
	}
	if l2, openErr := d.Open(b.certificate(b.identity, teamA, 3, host), b.now, w.shut); openErr == nil {
		t.Errorf("a connection that exchanged keys again opened a second link: %v", l2)
	}
	keeps(t, s, 1)
}
