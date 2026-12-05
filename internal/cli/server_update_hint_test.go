package cli

import (
	"net"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

const wantServerUpdateHint = "update the server: run `sudo cloudfield-server update` on its host; if `cloudfield-server` is not found, run `sudo aether-server update`"

// serveRefusingFeatures is a server that admits anyone and supports
// neither direct-tcpip channels nor subsystems.
func serveRefusingFeatures(t *testing.T) string {
	t.Helper()
	host := newHostKey(t)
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
		conn, chans, reqs, serr := ssh.NewServerConn(raw, config)
		if serr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		go ssh.DiscardRequests(reqs)
		for nc := range chans {
			if nc.ChannelType() != "session" {
				_ = nc.Reject(ssh.UnknownChannelType, "unknown channel type")
				continue
			}
			ch, requests, cerr := nc.Accept()
			if cerr != nil {
				return
			}
			for req := range requests {
				_ = req.Reply(false, nil)
			}
			_ = ch.Close()
		}
	}()
	return listener.Addr().String()
}

func TestAServerWithoutAFeatureIsToldBothUpdateCommands(t *testing.T) {
	disableAgent(t)
	dir := t.TempDir()
	conn, err := Dial(Config{
		Addr: serveRefusingFeatures(t), Key: filepath.Join(dir, "missing-key"), KnownHosts: filepath.Join(dir, "known_hosts"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	_, err = conn.Forward(TerminalForwardTarget, 0)
	if want := "the server does not support port forwarding; " + wantServerUpdateHint; err == nil || err.Error() != want {
		t.Errorf("Forward error = %v, want %q", err, want)
	}
	_, _, err = conn.RunSSH("run-gejd5cbk74")
	if want := "the server does not support ssh into a session; " + wantServerUpdateHint; err == nil || err.Error() != want {
		t.Errorf("RunSSH error = %v, want %q", err, want)
	}
	if !strings.Contains(ServerUpdateHint, "cloudfield-server") || !strings.Contains(ServerUpdateHint, "aether-server") {
		t.Errorf("ServerUpdateHint = %q, want both server commands", ServerUpdateHint)
	}
}
